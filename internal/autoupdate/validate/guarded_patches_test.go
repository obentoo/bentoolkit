package validate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// guardedEnvironment is what Portage leaves in ${T}/environment for an ebuild
// applying patches in every spelling the tree uses, functions as `declare -f`
// prints them.
const guardedEnvironment = `declare -a PATCHES=([0]="/x/files/foo-1.0-always.patch")
declare -x USE="abi_x86_64 on test"
src_configure ()
{
    use off && eapply "${FILESDIR}"/other-function.patch
}
src_prepare ()
{
    use off && PATCHES+=("${FILESDIR}"/${P}-a.patch "${FILESDIR}/${PN}-b.patch");
    use on || eapply "${FILESDIR}/unless.patch";
    use off && eapply "${DISTDIR}"/${P}-PR1.patch;
    ! use on && eapply "${FILESDIR}"/not.patch;
    use !on && eapply -p3 "${FILESDIR}"/bang.patch;
    use on && use off && eapply "${FILESDIR}/both.patch";
    use on && eapply "${FILESDIR}/selected.patch";
    use off || use on && eapply "${FILESDIR}/either-selected.patch";
    use off && {
        eapply "${FILESDIR}"/group.patch;
        cd foo || die
    };
    if use off || use gone; then
        PATCHES+=("${FILESDIR}"/block.patch);
        if use on; then
            eapply "${FILESDIR}"/nested.patch;
        fi;
        if [[ ${PV} == 9* ]]; then
            eapply "${FILESDIR}"/version.patch;
        fi;
    fi;
    case ${CHOST} in
        *-darwin*)
            use off && eapply "${FILESDIR}"/chost.patch
        ;;
    esac;
    in_iuse off && use off && eapply "${FILESDIR}"/iuse.patch;
    use off && eapply "${WORKDIR}"/patchset.patch;
    use off && doins "${FILESDIR}"/foo.conf;
    use off && eapply "${FILESDIR}"/foo-1.0-always.patch;
    cat > x <<-EOT
if use off; then
EOT

    default
}
pkg_postinst ()
{
    eapply "${FILESDIR}"/after-a-heredoc.patch
}
`

func TestLeftOutPatches_ReadsEverySpellingOfAUseGuard(t *testing.T) {
	var got []string
	patches, _ := leftOutPatches(guardedEnvironment, "foo", "1.0", []string{"foo-1.0-always.patch"})
	for _, p := range patches {
		got = append(got, p.name+" | "+p.when)
	}
	want := []string{
		"other-function.patch | use off",
		"foo-1.0-a.patch | use off",
		"foo-b.patch | use off",
		"unless.patch | ! ( use on )",
		"foo-1.0-PR1.patch | use off",
		"not.patch | ! use on",
		"bang.patch | use !on",
		"both.patch | use on && use off",
		"group.patch | use off",
		"block.patch | ( use off || use gone )",
		"nested.patch | ( use off || use gone ) && use on",
	}
	if !slices.Equal(got, want) {
		t.Errorf("left out:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got, _ := leftOutPatches(strings.Replace(guardedEnvironment, "declare -x USE=", "declare -x OTHER=", 1), "foo", "1.0", nil); got != nil {
		t.Errorf("without the build's USE nothing is known, got %v", got)
	}
}

// guardedRuns is a sandboxed build of an ebuild whose src_prepare is prepare:
// the run with this host's USE applies nothing, and each later one, told apart
// by the USE it is given, prints what second answers for it.
func guardedRuns(t *testing.T, prepare string, second func(use string) (string, error)) (BuildDeps, BuildRequest, *[]string) {
	t.Helper()
	deps, req, root := sandboxedBuild(t, nil, nil)
	var uses []string
	deps.RunAttached = func(cmd *exec.Cmd) ([]byte, error) {
		env := map[string]string{}
		for _, kv := range cmd.Env {
			name, value, _ := strings.Cut(kv, "=")
			env[name] = value
		}
		uses = append(uses, env["USE"]+" | "+env["FEATURES"])
		if len(uses) == 1 {
			writeFile(t, filepath.Join(env["PORTAGE_TMPDIR"], "portage", "media-plugins", "gst-plugins-qt6-1.29.2", "temp", "environment"),
				"declare -x USE=\"abi_x86_64 on\"\nsrc_prepare () \n{ \n"+prepare+"    default\n}\n")
			return []byte(configureOKNoPatchLog), nil
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
			t.Errorf("the first tree is still on disk during the second run: %v, %v", entries, err)
		}
		out, err := second(env["USE"])
		return []byte(out), err
	}
	return deps, req, &uses
}

const (
	vtkPrepare = "    if use cuda && use vtkm; then\n        eapply \"${FILESDIR}\"/viskores.patch;\n    fi;\n" +
		"    use gdal && eapply \"${DISTDIR}\"/PR13291.patch;\n    use on || eapply \"${FILESDIR}\"/off.patch;\n"
	vtkApplied = markerUnpacked + markerPreparing +
		" * Applying viskores.patch ...\n * Applying PR13291.patch ...\n * Applying off.patch ...\n" + markerPrepared
	vtkDied = markerUnpacked + markerPreparing + " * Applying viskores.patch ...\n" +
		"Hunk #1 FAILED at 57.\n1 out of 1 hunk FAILED -- saving rejects to file a.h.rej\n" +
		" * ERROR: media-plugins/gst-plugins-qt6-1.29.2::bentoo-staging failed (prepare phase):\n" +
		" *   patch -p1 -f -g0 --no-backup-if-mismatch failed with '/staged/files/viskores.patch'\n"
)

// sci-libs/vtk-9.7.2 was published with five patches upstream had merged, behind
// USE this host leaves off: src_prepare stopped for whoever enabled one, and
// 9.7.3 was READY with the same five.
func TestRunBuildGates_FailsAPatchOnlyAnotherUseApplies(t *testing.T) {
	deps, req, uses := guardedRuns(t, vtkPrepare, func(string) (string, error) { return vtkDied, errors.New("exit status 1") })
	gates, err := RunBuildGates(context.Background(), req, deps)
	if err != nil {
		t.Fatalf("RunBuildGates: %v", err)
	}
	if len(*uses) != 2 || !strings.HasSuffix((*uses)[1], " cuda vtkm gdal -on | -ccache") {
		t.Fatalf("runs = %q, want a second one that selects all three patches", *uses)
	}
	patches := gateNamed(t, gates, GatePatches)
	if patches.Outcome != OutcomeFailed || !strings.Contains(patches.Reason, `USE="cuda vtkm gdal -on"`) {
		t.Errorf("patches gate = %s: %s", patches.Outcome, patches.Reason)
	}
	if !slices.ContainsFunc(patches.Findings, func(f Finding) bool { return strings.Contains(f.Detail, "Hunk #1 FAILED at 57") }) {
		t.Errorf("the findings do not say what failed: %+v", patches.Findings)
	}
	if configure := gateNamed(t, gates, GateConfigure); configure.Outcome != OutcomePass {
		t.Errorf("configure ran and passed, got %s: %s", configure.Outcome, configure.Reason)
	}
}

func TestRunBuildGates_APassSaysWhatBecameOfThePatchesUseLeftOut(t *testing.T) {
	const fetchDeath = "!!! File PR13291.patch isn't fetched but unable to get it.\n"
	for name, tc := range map[string]struct {
		out        string
		err        error
		said, hush string
	}{
		"they apply": {out: vtkApplied, hush: "does not cover",
			said: `with USE="cuda vtkm gdal -on" it applied viskores.patch, PR13291.patch, off.patch as well`},
		"a flag cannot be set here": {out: strings.Replace(vtkApplied, " * Applying PR13291.patch ...\n", "", 1),
			said: "this pass does not cover PR13291.patch (use gdal)"},
		"no second run could start": {out: fetchDeath, err: errors.New("exit status 1"),
			said: `; this pass does not cover viskores.patch (use cuda && use vtkm): src_prepare could not be tried with USE="cuda vtkm": ` +
				"File PR13291.patch isn't fetched but unable to get it." +
				"; this pass does not cover PR13291.patch (use gdal): "},
	} {
		t.Run(name, func(t *testing.T) {
			deps, req, _ := guardedRuns(t, vtkPrepare, func(string) (string, error) { return tc.out, tc.err })
			gates, err := RunBuildGates(context.Background(), req, deps)
			if err != nil {
				t.Fatalf("RunBuildGates: %v", err)
			}
			patches := gateNamed(t, gates, GatePatches)
			if patches.Outcome != OutcomePass || !strings.Contains(patches.Reason, tc.said) {
				t.Errorf("patches gate = %s: %s\nwant it to say: %s", patches.Outcome, patches.Reason, tc.said)
			}
			if tc.hush != "" && strings.Contains(patches.Reason, tc.hush) {
				t.Errorf("patches gate says %q although nothing was left: %s", tc.hush, patches.Reason)
			}
		})
	}
}

// USE=test was enough to refuse everything vtk's flags select together.
func TestRunBuildGates_TriesEachConditionAloneWhenTheyCannotBeSetTogether(t *testing.T) {
	const refused = "\n  The following REQUIRED_USE flag constraints are unsatisfied:\n    cuda? ( !gdal )\n\n" +
		"  The above constraints are a subset of the following complete expression:\n    cuda? ( !gdal ) java? ( rendering )\n"
	only := func(applied string) string {
		return markerUnpacked + markerPreparing + " * Applying " + applied + " ...\n" + markerPrepared
	}
	for name, tc := range map[string]struct {
		gdal    string
		gdalErr error
		outcome Outcome
		said    []string
	}{
		"all apply": {gdal: only("PR13291.patch"), outcome: OutcomePass, said: []string{
			`with USE="gdal" it applied PR13291.patch as well`, `with USE="-on" it applied off.patch as well`,
			`does not cover viskores.patch (use cuda && use vtkm): src_prepare could not be tried with USE="cuda vtkm": REQUIRED_USE is not met: cuda? ( !gdal )`,
		}},
		"one does not": {gdal: strings.ReplaceAll(vtkDied, "viskores", "PR13291"), gdalErr: errors.New("exit status 1"),
			outcome: OutcomeFailed, said: []string{`with USE="gdal", which`}},
	} {
		t.Run(name, func(t *testing.T) {
			deps, req, _ := guardedRuns(t, vtkPrepare, func(use string) (string, error) {
				switch {
				case strings.Contains(use, "cuda"):
					return refused, errors.New("exit status 1")
				case strings.Contains(use, "gdal"):
					return tc.gdal, tc.gdalErr
				}
				return only("off.patch"), nil
			})
			gates, err := RunBuildGates(context.Background(), req, deps)
			if err != nil {
				t.Fatalf("RunBuildGates: %v", err)
			}
			patches := gateNamed(t, gates, GatePatches)
			if patches.Outcome != tc.outcome {
				t.Errorf("patches gate = %s, want %s", patches.Outcome, tc.outcome)
			}
			for _, said := range tc.said {
				if !strings.Contains(patches.Reason, said) {
					t.Errorf("the reason does not say %q:\n%s", said, patches.Reason)
				}
			}
		})
	}
}

func TestRunBuildGates_RunsOnceWhenNoPatchWasLeftOut(t *testing.T) {
	deps, req, uses := guardedRuns(t, "    eapply \"${FILESDIR}\"/always.patch;\n", nil)
	if _, err := RunBuildGates(context.Background(), req, deps); err != nil || len(*uses) != 1 {
		t.Errorf("runs = %q, %v; want one", *uses, err)
	}
}

// USE=test is Portage's to set, from FEATURES.
func TestRunBuildGates_SelectsATestPatchThroughFeatures(t *testing.T) {
	deps, req, uses := guardedRuns(t, "    use test && eapply \"${FILESDIR}\"/tests.patch;\n",
		func(string) (string, error) { return vtkApplied, nil })
	if _, err := RunBuildGates(context.Background(), req, deps); err != nil {
		t.Fatal(err)
	}
	if len(*uses) != 2 || !strings.HasSuffix((*uses)[1], " test | test -ccache") {
		t.Errorf("runs = %q", *uses)
	}
}

// A broken first run has nothing to add a second one to.
func TestRunBuildGates_AFailedBuildIsNotRunTwice(t *testing.T) {
	deps, req, uses := guardedRuns(t, vtkPrepare, nil)
	first := deps.RunAttached
	deps.RunAttached = func(cmd *exec.Cmd) ([]byte, error) {
		_, _ = first(cmd)
		return []byte(configureFailLog), errors.New("exit status 1")
	}
	if _, err := RunBuildGates(context.Background(), req, deps); err != nil || len(*uses) != 1 {
		t.Errorf("runs = %q, %v; want one", *uses, err)
	}
}
