package autoupdate

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/obentoo/bentoolkit/internal/common/procgroup"
)

const (
	// vendorUploadTimeout bounds one run of autoupdate.vendor.upload_command.
	vendorUploadTimeout = 5 * time.Minute
	// vendorVerifyAttempts and vendorVerifyWait shape the check of the served
	// bytes after an upload: a CDN can still answer from the 404 it cached for
	// the probe a few moments earlier.
	vendorVerifyAttempts = 3
	vendorVerifyWait     = 2 * time.Second
	// vendorUploadTailSize bounds how much of the upload command's combined
	// output is kept for the error message.
	vendorUploadTailSize = 4 << 10
	// vendorKeptDir is the directory, at the root of a staged tree, an
	// unpublished vendor tarball is kept in for the operator to upload.
	vendorKeptDir = ".bentoo-vendor"
)

var (
	// ErrVendorUpload marks a generated vendor tarball whose publication was not
	// proved: the upload command failed or timed out, the served bytes differ
	// from the generated ones, or the tarball changed before it was published.
	ErrVendorUpload = errors.New("vendor tarball upload failed")
	// ErrVendorUploadPending marks a generated vendor tarball that was kept
	// rather than published because no upload command is configured. Its
	// wrapped text names the kept path and the URL it must be served from.
	ErrVendorUploadPending = errors.New("vendor tarball upload pending")
)

// uploadLocks holds one lock per distfile address. Packages that share an
// archive are promoted at the same time, and on 2026-12-31 media-libs/mesa and
// dev-util/mesa_clc both found the address empty and both uploaded the same
// file. The second one now waits, and finds it served.
type uploadLocks struct {
	mu    sync.Mutex
	byURI map[string]*sync.Mutex
}

// lock waits for uri and returns its release. A nil receiver locks nothing.
func (u *uploadLocks) lock(uri string) func() {
	if u == nil {
		return func() {}
	}
	u.mu.Lock()
	if u.byURI == nil {
		u.byURI = make(map[string]*sync.Mutex)
	}
	l := u.byURI[uri]
	if l == nil {
		l = &sync.Mutex{}
		u.byURI[uri] = l
	}
	u.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// publishVendorDistfile runs right before a staged candidate is promoted. When
// the vendor step generated a tarball in this run, the candidate may only be
// published once that tarball is served: it is uploaded with the configured
// command and the served bytes are compared with the digested ones, or, with
// no command configured, kept in the staged tree and the package failed as
// "upload pending". A returned error has already been recorded by failApply.
func (a *Applier) publishVendorDistfile(ctx context.Context, cand candidatePaths, pkg, version string, out VendorOutcome, result *ApplyResult) error {
	if !out.Generated {
		return nil
	}
	a.substage(result, pkg, "upload")
	// Only the bytes the Manifest digested may be published.
	if sum, err := fileSHA512(out.Tarball); err != nil || sum != out.SHA512 {
		if err == nil {
			err = fmt.Errorf("sha512 %s now, %s digested", sum, out.SHA512)
		}
		return a.failVendor(pkg, result, vendorUploadError(pkg, version, out.URI,
			"generated tarball changed or vanished before publication", err))
	}
	defer a.uploads.lock(out.URI)()
	if out.Mirror {
		served, err := a.mirrorServed(ctx, pkg, version, out)
		if err != nil {
			return a.failVendor(pkg, result, err)
		}
		if served {
			return nil
		}
	}
	if len(a.vendorConfig.UploadCommand) == 0 {
		return a.parkVendorTarball(cand, pkg, version, out, result)
	}
	if err := a.uploadVendorTarball(ctx, pkg, version, out); err != nil {
		return a.failVendor(pkg, result, err)
	}
	if err := a.verifyServedVendor(ctx, pkg, version, out); err != nil {
		return a.failVendor(pkg, result, err)
	}
	a.logger().Info("vendor: served tarball matches the generated one",
		"package", pkg, "version", version, "uri", out.URI)
	return nil
}

// publishRetainedVendor publishes the tarball a retained tree digests before
// the tree is promoted (see retainedVendor). A tarball already served with the
// bytes the Manifest digests is accepted as published, whoever uploaded it:
// the operator by hand, or an earlier apply whose upload succeeded and whose
// promotion failed afterwards. Uploading it again, even with an upload
// command, only makes the retry depend on credentials that may have expired
// since (proton-mail-bridge-3.27.3, 2026-12-21). Otherwise it is the same
// publication as on the gating path.
func (a *Applier) publishRetainedVendor(ctx context.Context, cand candidatePaths, pkg, version string, out VendorOutcome, result *ApplyResult) error {
	if !out.Generated {
		return nil
	}
	if a.vendorServed(ctx, out) {
		a.logger().Info("vendor: the kept tarball is already served with the digested bytes",
			"package", pkg, "version", version, "uri", out.URI)
		return nil
	}
	return a.publishVendorDistfile(ctx, cand, pkg, version, out, result)
}

// vendorServed reports whether out.URI serves the bytes out.SHA512 digests,
// asking once: it decides between "already uploaded" and "upload pending", and
// a wrong no costs only the pending answer it would have given anyway.
func (a *Applier) vendorServed(ctx context.Context, out VendorOutcome) bool {
	if a.httpClient == nil {
		return false
	}
	// The origin is asked first through a fresh query string, so an operator
	// who has not uploaded yet does not get the bare URL's 404 cached. Only
	// once the object exists is the bare URL, the one users fetch, asked.
	served, err := a.servedSHA512(ctx, cacheBypassURI(out.URI))
	if err != nil || served != out.SHA512 {
		a.logger().Debug("vendor: the kept tarball is not served yet", "uri", out.URI, "err", err)
		return false
	}
	served, err = a.servedSHA512(ctx, out.URI)
	if err != nil {
		a.logger().Debug("vendor: the origin serves the kept tarball but its URL does not", "uri", out.URI, "err", err)
		return false
	}
	return served == out.SHA512
}

// keepUnpublishedVendor copies a tarball this run generated and did not
// publish into the staged tree at root, before the run's distdir is removed,
// so the next --apply can publish it from there. A copy that fails is a WARN:
// the record then names a tarball the tree does not hold, and the apply
// refuses to promote the tree and says so.
func (a *Applier) keepUnpublishedVendor(root, pkg, version string, out VendorOutcome) {
	if root == "" || !out.Generated {
		return
	}
	dir := filepath.Join(root, vendorKeptDir)
	if sum, err := fileSHA512(filepath.Join(dir, out.File)); err == nil && sum == out.SHA512 {
		return
	}
	kept, err := keepVendorTarball(out.Tarball, dir, out.File)
	if err != nil {
		a.logger().Warn("vendor: the generated tarball could not be kept in the staged tree; the next apply cannot publish it",
			"package", pkg, "version", version, "root", root, "err", err)
		return
	}
	a.logger().Info("vendor: generated tarball kept in the staged tree for the apply to publish",
		"package", pkg, "version", version, "path", kept, "uri", out.URI)
}

// uploadVendorTarball runs the upload command, without a shell, on the
// caller's context in its own process group, bounded by vendorUploadTimeout.
func (a *Applier) uploadVendorTarball(ctx context.Context, pkg, version string, out VendorOutcome) error {
	argv := vendorUploadArgv(a.vendorConfig.UploadCommand, out.Tarball, out.File)
	a.logger().Info("vendor: uploading the generated tarball",
		"package", pkg, "version", version, "program", argv[0], "uri", out.URI)
	a.logger().Debug("vendor: upload command", "package", pkg, "version", version,
		"command", loggableUploadCommand(a.vendorConfig.UploadCommand))

	uctx, cancel := context.WithTimeout(ctx, vendorUploadTimeout)
	defer cancel()
	cmd := a.execCommand(uctx, argv[0], argv[1:]...)
	tail := &tailWriter{max: vendorUploadTailSize}
	cmd.Stdout = tail
	cmd.Stderr = tail
	procgroup.Group(cmd)
	err := procgroup.Result(cmd, cmd.Run())
	if err == nil {
		return nil
	}
	reason := "upload command failed"
	if ctx.Err() == nil && errors.Is(uctx.Err(), context.DeadlineExceeded) {
		reason = fmt.Sprintf("upload command timed out after %s", vendorUploadTimeout)
	}
	// The output stays out of the error, which reaches pending.json and the
	// terminal: upload programs echo request headers and signing details on
	// failure. It is logged at DEBUG with every argv value masked.
	a.logger().Debug("vendor: upload command output", "package", pkg, "version", version,
		"output", redactArgv(tail.text(), argv[1:]))
	return vendorUploadError(pkg, version, out.URI, reason,
		fmt.Errorf("%s: %w (output at debug log level)", argv[0], err))
}

// redactArgv masks every argv value of eight bytes or more inside text, so a
// literal credential passed as an argument is not echoed back by the log.
func redactArgv(text string, args []string) string {
	for _, arg := range args {
		if len(arg) >= 8 {
			text = strings.ReplaceAll(text, arg, "<argv>")
		}
	}
	return text
}

// loggableUploadCommand is the configured upload command as the debug log may
// show it: the program, then each argument with the same rule redactArgv
// applies to the output, an argument of eight bytes or more masked, unless it
// carries a {path} or {file} placeholder and so says where the tarball goes.
// It reads the template, never the substituted argv, so a literal credential
// written into the command is never logged.
func loggableUploadCommand(command []string) []string {
	shown := make([]string, len(command))
	for i, elem := range command {
		switch {
		case i == 0, len(elem) < 8,
			strings.Contains(elem, "{path}"), strings.Contains(elem, "{file}"):
			shown[i] = elem
		default:
			shown[i] = "<argv>"
		}
	}
	return shown
}

// vendorUploadArgv substitutes {path} and {file} inside every element of
// command in a single pass, so a placeholder that appears in a substituted
// value is never substituted again.
func vendorUploadArgv(command []string, path, file string) []string {
	r := strings.NewReplacer("{path}", path, "{file}", file)
	argv := make([]string, len(command))
	for i, elem := range command {
		argv[i] = r.Replace(elem)
	}
	return argv
}

// verifyServedVendor downloads the vendor URI and compares its SHA512 with the
// generated tarball's, trying vendorVerifyAttempts times vendorVerifyWait
// apart before calling a difference final.
func (a *Applier) verifyServedVendor(ctx context.Context, pkg, version string, out VendorOutcome) error {
	if a.httpClient == nil {
		return vendorUploadError(pkg, version, out.URI, "served tarball not verified", errors.New("no HTTP client configured"))
	}
	var last error
	for attempt := 1; attempt <= vendorVerifyAttempts; attempt++ {
		if attempt > 1 {
			if err := a.httpClient.Wait(ctx, vendorVerifyWait); err != nil {
				return vendorUploadError(pkg, version, out.URI, "served tarball not verified", err)
			}
		}
		served, err := a.servedSHA512(ctx, out.URI)
		if errors.Is(err, errServedNotFound) {
			err = a.cachedNotFound(ctx, out)
		}
		switch {
		case err != nil:
			last = vendorUploadError(pkg, version, out.URI, "served tarball could not be downloaded", err)
		case served != out.SHA512:
			last = vendorUploadError(pkg, version, out.URI, "served digest differs",
				fmt.Errorf("sha512 %s served, %s generated; the uploaded object must be removed or replaced "+
					"before the next run, which would digest whatever is served", served, out.SHA512))
		default:
			return nil
		}
		a.logger().Warn("vendor: served tarball not proved yet", "package", pkg, "version", version,
			"uri", out.URI, "attempt", attempt, "error", last)
	}
	return last
}

// servedSHA512 downloads uri past any cache that honours no-cache and returns
// the hex SHA512 of the body; any answer but 200 is an error.
func (a *Applier) servedSHA512(ctx context.Context, uri string) (string, error) {
	dctx, cancel := context.WithTimeout(ctx, vendorDownloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(dctx, http.MethodGet, uri, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := a.httpClient.DownloadRequest(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", errServedNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	h := sha512.New()
	if _, err := io.Copy(h, resp.Body); err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// errServedNotFound is a 404 from the vendor URI during verification.
var errServedNotFound = errors.New("HTTP 404")

// cacheBypassURI returns uri with a query string no earlier request used. A
// distfiles CDN keys its cache on the query string and keeps a 404 for a year
// regardless of no-cache (distfiles.obentoo.org, 2026-11-20 and 2026-12-21),
// so any request made before an upload must carry one: a bare-URL probe would
// leave every user's later fetch on that cached 404 until a manual purge.
func cacheBypassURI(uri string) string {
	sep := "?"
	if strings.Contains(uri, "?") {
		sep = "&"
	}
	return fmt.Sprintf("%s%sbentoo-verify=%d", uri, sep, time.Now().UnixNano())
}

// cachedNotFound tells an object that was never served from one a CDN still
// answers 404 for: a distfiles CDN can cache a 404 for a year and ignore
// no-cache, while a query string is part of its cache key. When the origin,
// reached through a fresh query string, serves the generated bytes, the error
// names the purge the operator owes, because every user's fetch would still
// get the cached 404.
func (a *Applier) cachedNotFound(ctx context.Context, out VendorOutcome) error {
	served, err := a.servedSHA512(ctx, cacheBypassURI(out.URI))
	if err != nil || served != out.SHA512 {
		return errServedNotFound
	}
	return fmt.Errorf("the origin serves it but the CDN still answers 404 from its cache: "+
		"purge %s from the CDN cache, then re-run --apply", out.URI)
}

// parkVendorTarball keeps the generated tarball inside the candidate's staged
// tree and fails the package as "upload pending", naming where the tarball
// was kept and the URL it must be served from.
func (a *Applier) parkVendorTarball(cand candidatePaths, pkg, version string, out VendorOutcome, result *ApplyResult) error {
	kept, err := keepVendorTarball(out.Tarball, filepath.Join(cand.repoRoot, vendorKeptDir), out.File)
	if err != nil {
		return a.failVendor(pkg, result, vendorUploadError(pkg, version, out.URI,
			"generated tarball could not be kept in the staged tree", err))
	}
	result.StagedPath = cand.repoRoot
	a.logger().Info("vendor: no upload command; tarball kept for a manual upload",
		"package", pkg, "version", version, "path", kept, "uri", out.URI)
	return a.failVendor(pkg, result, fmt.Errorf("%w: %s-%s: upload %s to %s",
		ErrVendorUploadPending, pkg, version, kept, out.URI))
}

// keepVendorTarball copies src to dir/file, world-readable like a distfile,
// through a temporary file so a partial copy never takes the final name.
func keepVendorTarball(src, dir, file string) (string, error) {
	if dest := filepath.Join(dir, file); filepath.Clean(src) == dest {
		// Already kept: the retained tree's own copy is being published.
		return dest, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G301: a directory of distfiles inside the staged tree, readable like one
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+file+".part-")
	if err != nil {
		return "", fmt.Errorf("keep %s: %w", file, err)
	}
	err = copyFileInto(tmp, src)
	dest := filepath.Join(dir, file)
	if err == nil {
		err = os.Rename(tmp.Name(), dest)
	}
	if err != nil {
		return "", errors.Join(fmt.Errorf("keep %s: %w", file, err), os.Remove(tmp.Name()))
	}
	return dest, nil
}

// copyFileInto copies the file at src into tmp, makes it world-readable and
// closes tmp.
func copyFileInto(tmp *os.File, src string) error {
	in, err := os.Open(src) //nolint:gosec // G304: the tarball the vendor step generated in this run's distdir
	if err != nil {
		return errors.Join(err, tmp.Close())
	}
	_, err = io.Copy(tmp, in)
	err = errors.Join(err, in.Close())
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	return errors.Join(err, tmp.Close())
}

// failVendor records err as the apply's failure and returns what failApply
// returned, which names a pending-status write that also failed.
func (a *Applier) failVendor(pkg string, result *ApplyResult, err error) error {
	_, err = a.failApply(pkg, result, err)
	return err
}

// vendorUploadError wraps a publication failure with the package, version,
// vendor URL and reason.
func vendorUploadError(pkg, version, uri, reason string, err error) error {
	return fmt.Errorf("%w: %s-%s: %s: %s: %w", ErrVendorUpload, pkg, version, uri, reason, err)
}

// tailWriter keeps the last max bytes written to it.
type tailWriter struct {
	max int
	buf []byte
	cut bool // earlier output was dropped
}

func (t *tailWriter) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) > t.max {
		p, t.cut = p[len(p)-t.max:], true
	}
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf, t.cut = append(t.buf[:0], t.buf[over:]...), true
	}
	return n, nil
}

// text formats the kept output for an error message, starting on a whole
// UTF-8 sequence; it is empty when the command printed nothing.
func (t *tailWriter) text() string {
	out := strings.TrimRight(string(t.buf), " \t\r\n")
	if t.cut {
		for i := 0; i < utf8.UTFMax && out != "" && !utf8.RuneStart(out[0]); i++ {
			out = out[1:]
		}
	}
	if out == "" {
		return ""
	}
	return "\n" + out
}

// VendorUploadAction returns the "upload <path> to <uri>" action an
// ErrVendorUploadPending error carries; ok is false for any other error. The
// error text is the single source of the kept path and the URL, so every
// renderer reads them from here.
func VendorUploadAction(err error) (action string, ok bool) {
	if !errors.Is(err, ErrVendorUploadPending) {
		return "", false
	}
	msg := err.Error()
	i := strings.LastIndex(msg, ": upload ")
	if i < 0 {
		return "", false
	}
	return msg[i+len(": "):], true
}
