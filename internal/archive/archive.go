// Package archive discovers completed archive files under watch folders and
// extracts them into a target directory.
//
// ZIP is handled in pure Go so that the common case needs no external binary;
// GBK-encoded member names (typical for Chinese Windows archives) are decoded.
// RAR and 7z are delegated to an installed 7z or unrar binary. Nothing here
// contacts the network and nothing deletes a source archive unless the caller
// explicitly asks for it and every member extracted successfully.
package archive

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

const (
	ExtZip = ".zip"
	ExtRar = ".rar"
	Ext7z  = ".7z"

	// DefaultMaxTotalBytes caps the expanded size of one archive. It protects
	// against zip bombs in the same spirit as the resource-exchange importer.
	DefaultMaxTotalBytes int64 = 32 << 30
	// DefaultMaxFiles caps member count per archive.
	DefaultMaxFiles = 20000
	// DefaultMaxNameBytes caps a single member path.
	DefaultMaxNameBytes = 4096
)

var (
	ErrUnsupported   = errors.New("unsupported archive type")
	ErrNoExtractor   = errors.New("no extractor available for this archive type")
	ErrEncrypted     = errors.New("archive is password protected")
	ErrUnsafePath    = errors.New("archive member escapes the output directory")
	ErrLimitExceeded = errors.New("archive exceeds the configured limit")
	// ErrSymlinkMember marks an archive that contains a symlink. Extractors
	// honour symlinks literally, so a link like "x -> /etc/passwd" can read or
	// overwrite files outside the library; such archives are refused whole.
	ErrSymlinkMember = errors.New("archive contains a symbolic link")
)

// Candidate is one archive file that is ready to be extracted.
type Candidate struct {
	Path    string    `json:"path"`
	Kind    string    `json:"kind"`
	Size    int64     `json:"size_bytes"`
	ModTime time.Time `json:"modified_at"`
}

// Options controls a single extraction.
type Options struct {
	Passwords     []string
	MaxTotalBytes int64
	MaxFiles      int
	Timeout       time.Duration
	// KeepFiles leaves the expanded members on disk. It is always true: the
	// extracted library is the product. It exists so callers can assert intent.
	KeepFiles bool
}

// Result describes the outcome of one extraction.
type Result struct {
	Path      string   `json:"path"`
	OutputDir string   `json:"output_dir"`
	Kind      string   `json:"kind"`
	Files     int      `json:"files"`
	Bytes     int64    `json:"bytes"`
	Method    string   `json:"method"`
	Warnings  []string `json:"warnings,omitempty"`
}

// Kind classifies a path by extension.
func Kind(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ExtZip:
		return "zip"
	case ExtRar:
		return "rar"
	case Ext7z:
		return "7z"
	default:
		return ""
	}
}

// Fingerprint identifies one exact archive file: path, size, and modification
// time. Re-downloading a file changes at least the mtime, so it is processed
// again, while an untouched archive is skipped on later passes.
func Fingerprint(candidate Candidate) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d",
		candidate.Path, candidate.Size, candidate.ModTime.UTC().UnixNano())))
	return hex.EncodeToString(sum[:])
}

// Collect walks root and returns archives older than minAge. Files that are
// still being written (recent mtime) are skipped so a download in progress is
// never extracted half-way.
func Collect(root string, minAge time.Duration, now time.Time) ([]Candidate, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, errors.New("watch path is required")
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("watch path %q is not a directory", root)
	}
	if minAge < 0 {
		minAge = 0
	}
	cutoff := now.Add(-minAge)
	var out []Candidate
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if path != root && strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		kind := Kind(path)
		if kind == "" {
			return nil
		}
		fileInfo, err := entry.Info()
		if err != nil {
			return err
		}
		if !fileInfo.Mode().IsRegular() {
			return nil
		}
		if fileInfo.ModTime().After(cutoff) {
			return nil
		}
		out = append(out, Candidate{
			Path: path, Kind: kind, Size: fileInfo.Size(), ModTime: fileInfo.ModTime().UTC(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// Extract unpacks one archive into outputDir. Members are expanded into an
// isolated staging directory that is validated (no symlinks, size and file
// limits) before it is moved into place, so a failed or cancelled run never
// leaves a half-written library behind. Member paths that would escape
// outputDir are rejected rather than silently rewritten.
func Extract(ctx context.Context, path, outputDir string, opts Options) (Result, error) {
	kind := Kind(path)
	if kind == "" {
		return Result{}, ErrUnsupported
	}
	if strings.TrimSpace(outputDir) == "" {
		return Result{}, errors.New("output directory is required")
	}
	switch kind {
	case "zip":
		return extractZipArchive(ctx, path, outputDir, opts)
	default:
		return extractExternal(ctx, path, outputDir, opts, kind)
	}
}

type written struct {
	files int
	bytes int64
}

// extractZipArchive handles the pure-Go ZIP path. Encrypted archives cannot be
// read by archive/zip, so they fall back to an external extractor that gets the
// same staging/validation treatment.
func extractZipArchive(ctx context.Context, path, outputDir string, opts Options) (Result, error) {
	result := Result{Path: path, OutputDir: outputDir, Kind: "zip"}
	staging, cleanup, err := newStaging(outputDir)
	if err != nil {
		return result, err
	}
	defer cleanup()
	written, warnings, err := extractZip(ctx, path, staging, opts)
	result.Files, result.Bytes, result.Warnings, result.Method = written.files, written.bytes, warnings, "go-zip"
	if errors.Is(err, ErrEncrypted) {
		return extractExternal(ctx, path, outputDir, opts, "zip")
	}
	if err != nil {
		return result, err
	}
	if err := commitStaging(staging, outputDir, opts); err != nil {
		return result, err
	}
	return result, nil
}

// newStaging creates a private extraction directory next to outputDir so the
// final move is a same-filesystem rename.
func newStaging(outputDir string) (string, func(), error) {
	absolute, err := filepath.Abs(outputDir)
	if err != nil {
		return "", nil, err
	}
	parent := filepath.Dir(absolute)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", nil, err
	}
	staging, err := os.MkdirTemp(parent, ".mgb-extract-*")
	if err != nil {
		return "", nil, err
	}
	return staging, func() { _ = os.RemoveAll(staging) }, nil
}

// commitStaging validates the expanded tree and moves it into outputDir. Any
// failure leaves outputDir untouched.
func commitStaging(staging, outputDir string, opts Options) error {
	if err := inspectStaging(staging, opts); err != nil {
		return err
	}
	absolute, err := filepath.Abs(outputDir)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(absolute); errors.Is(err, fs.ErrNotExist) {
		return os.Rename(staging, absolute)
	} else if err != nil {
		return err
	}
	// outputDir already exists: merge entry by entry. Renaming refuses to
	// clobber, which surfaces a conflicting library instead of silently
	// overwriting previously extracted content.
	entries, err := os.ReadDir(staging)
	if err != nil {
		return err
	}
	type stagedEntry struct {
		source string
		target string
	}
	staged := make([]stagedEntry, 0, len(entries))
	for _, entry := range entries {
		source := filepath.Join(staging, entry.Name())
		target := filepath.Join(absolute, entry.Name())
		if _, statErr := os.Lstat(target); statErr == nil {
			return fmt.Errorf("%w: %s already exists in output directory", ErrUnsafePath, entry.Name())
		} else if !errors.Is(statErr, fs.ErrNotExist) {
			return statErr
		}
		staged = append(staged, stagedEntry{source: source, target: target})
	}
	// Preflight every target before moving anything. Otherwise a conflict on
	// the second entry would leave the first entry already merged into the
	// existing output directory.
	for _, entry := range staged {
		if err := os.Rename(entry.source, entry.target); err != nil {
			return err
		}
	}
	return nil
}

// inspectStaging rejects symlinks and enforces the file/byte limits before any
// expanded content reaches the library directory.
func inspectStaging(staging string, opts Options) error {
	maxTotal := opts.MaxTotalBytes
	if maxTotal <= 0 {
		maxTotal = DefaultMaxTotalBytes
	}
	maxFiles := opts.MaxFiles
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFiles
	}
	files := 0
	var bytes int64
	err := filepath.WalkDir(staging, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return ErrSymlinkMember
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return ErrSymlinkMember
		}
		files++
		if files > maxFiles {
			return ErrLimitExceeded
		}
		bytes += info.Size()
		if bytes > maxTotal {
			return ErrLimitExceeded
		}
		return nil
	})
	return err
}

func extractZip(ctx context.Context, path, outputDir string, opts Options) (written, []string, error) {
	reader, err := zip.OpenReader(path)
	if err != nil {
		if errors.Is(err, zip.ErrAlgorithm) {
			return written{}, nil, ErrEncrypted
		}
		return written{}, nil, err
	}
	defer reader.Close()

	maxTotal := opts.MaxTotalBytes
	if maxTotal <= 0 {
		maxTotal = DefaultMaxTotalBytes
	}
	maxFiles := opts.MaxFiles
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFiles
	}
	root, err := filepath.Abs(outputDir)
	if err != nil {
		return written{}, nil, err
	}

	var total written
	var warnings []string
	// Most scene releases wrap every member in one folder that repeats the
	// archive name. Stripping it keeps output/<archive>/<file> instead of
	// output/<archive>/<archive>/<file>.
	stripPrefix := commonRoot(reader.File)
	for _, member := range reader.File {
		if err := ctx.Err(); err != nil {
			return total, warnings, err
		}
		// Bit 0 of the general purpose flags marks an encrypted member.
		if member.Flags&0x1 != 0 {
			return total, warnings, ErrEncrypted
		}
		name := decodeMemberName(member)
		if len(name) > DefaultMaxNameBytes {
			return total, warnings, ErrLimitExceeded
		}
		// Validate the raw member name first. Folding a top-level directory
		// must never turn an unsafe "../x" member into a safe-looking one.
		if _, err := resolveMember(root, strings.ReplaceAll(name, `\`, "/")); err != nil {
			return total, warnings, err
		}
		if member.Mode()&os.ModeSymlink != 0 {
			return total, warnings, ErrSymlinkMember
		}
		if stripPrefix != "" {
			name = strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), stripPrefix+"/")
			if name == "" {
				continue
			}
		}
		target, err := resolveMember(root, name)
		if err != nil {
			return total, warnings, err
		}
		if member.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return total, warnings, err
			}
			continue
		}
		if !member.Mode().IsRegular() {
			return total, warnings, ErrSymlinkMember
		}
		total.files++
		if total.files > maxFiles {
			return total, warnings, ErrLimitExceeded
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return total, warnings, err
		}
		n, err := copyMember(ctx, member, target, maxTotal-total.bytes)
		total.bytes += n
		if err != nil {
			return total, warnings, err
		}
	}
	return total, warnings, nil
}

func copyMember(ctx context.Context, member *zip.File, target string, budget int64) (int64, error) {
	if budget <= 0 {
		return 0, ErrLimitExceeded
	}
	source, err := member.Open()
	if err != nil {
		return 0, err
	}
	defer source.Close()
	destination, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	defer destination.Close()
	limit := io.LimitReader(source, budget+1)
	written, err := io.Copy(destination, &contextReader{ctx: ctx, reader: limit})
	if err != nil {
		return written, err
	}
	if written > budget {
		return written, ErrLimitExceeded
	}
	return written, destination.Close()
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (c *contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.reader.Read(p)
}

// resolveMember joins name under root and refuses anything that would escape.
func resolveMember(root, name string) (string, error) {
	cleaned := strings.TrimSpace(strings.ReplaceAll(name, `\`, "/"))
	if cleaned == "" {
		return "", ErrUnsafePath
	}
	if strings.HasPrefix(cleaned, "/") {
		return "", ErrUnsafePath
	}
	if strings.Contains(cleaned, "\x00") {
		return "", ErrUnsafePath
	}
	if filepath.IsAbs(cleaned) || filepath.VolumeName(cleaned) != "" {
		return "", ErrUnsafePath
	}
	// A Windows drive prefix is rejected on every platform so an archive built
	// on one host cannot slip an absolute path past a Linux extractor.
	if len(cleaned) >= 2 && cleaned[1] == ':' {
		return "", ErrUnsafePath
	}
	for _, part := range strings.Split(cleaned, "/") {
		if part == ".." {
			return "", ErrUnsafePath
		}
	}
	target := filepath.Join(root, filepath.FromSlash(cleaned))
	relative, err := filepath.Rel(root, target)
	if err != nil {
		return "", ErrUnsafePath
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", ErrUnsafePath
	}
	return target, nil
}

// decodeMemberName returns a UTF-8 member name. Bit 11 marks UTF-8 names; names
// without it from Windows tools are commonly GBK, so that is tried next.
func decodeMemberName(member *zip.File) string {
	name := member.Name
	if member.Flags&0x800 != 0 || utf8.ValidString(name) {
		return name
	}
	decoded, _, err := transform.String(simplifiedchinese.GBK.NewDecoder(), name)
	if err != nil {
		return name
	}
	return decoded
}

// commonRoot returns the single top-level directory shared by every member, or
// "" when members live at different depths or there is more than one root.
func commonRoot(members []*zip.File) string {
	root := ""
	for _, member := range members {
		name := strings.TrimSpace(strings.TrimPrefix(strings.ReplaceAll(decodeMemberName(member), `\`, "/"), "/"))
		parts := strings.Split(name, "/")
		if unsafeCommonSegment(parts) {
			return ""
		}
		index := strings.Index(name, "/")
		if index <= 0 {
			return ""
		}
		candidate := name[:index]
		if candidate == "." || candidate == ".." || strings.Contains(candidate, "\x00") {
			return ""
		}
		if root == "" {
			root = candidate
			continue
		}
		if root != candidate {
			return ""
		}
	}
	return root
}

// unsafeCommonSegment reports whether any path segment is a special "." / ".."
// segment. Such archives are handled by the normal per-member validation so a
// traversal attempt cannot be folded away.
func unsafeCommonSegment(parts []string) bool {
	for _, part := range parts {
		if part == "." || part == ".." {
			return true
		}
	}
	return false
}

func extractExternal(ctx context.Context, path, outputDir string, opts Options, kind string) (Result, error) {
	result := Result{Path: path, OutputDir: outputDir, Kind: kind}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = time.Hour
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	archivePath, err := filepath.Abs(path)
	if err != nil {
		return result, err
	}
	absoluteOutput, err := filepath.Abs(outputDir)
	if err != nil {
		return result, err
	}

	// External extractors honour whatever paths are stored in the archive, so
	// list every member first and reject the archive before writing anything.
	// A listing failure is fatal: continuing would let an archive with an
	// unreadable (for example encrypted) header bypass the checks below.
	entries, _, listErr := listExternal(runCtx, archivePath, opts.Passwords)
	if listErr != nil {
		return result, listErr
	}
	if err := validateEntries(entries, opts); err != nil {
		return result, err
	}

	candidates := externalCommands(kind, archivePath, absoluteOutput, opts.Passwords)
	if len(candidates) == 0 {
		return result, ErrNoExtractor
	}
	var lastErr error
	for _, command := range candidates {
		if _, lookErr := exec.LookPath(command.name); lookErr != nil {
			continue
		}
		// Every attempt gets a fresh staging directory. A failed extractor
		// leaves partial files behind, and reusing that tree would let the next
		// extractor inherit unvalidated content.
		staging, cleanup, stageErr := newStaging(absoluteOutput)
		if stageErr != nil {
			return result, stageErr
		}
		args := replaceOutputArgs(command.args, absoluteOutput, staging)
		cmd := exec.CommandContext(runCtx, command.name, args...)
		cmd.Dir = filepath.Dir(archivePath)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		runErr := cmd.Run()
		if runErr != nil && runCtx.Err() != nil {
			cleanup()
			return result, runCtx.Err()
		}
		if runErr != nil {
			cleanup()
			message := stderr.String()
			lastErr = fmt.Errorf("%s: %w: %s", command.name, runErr, clip(message, 400))
			if looksEncrypted(message) {
				lastErr = fmt.Errorf("%w: %s", ErrEncrypted, clip(message, 400))
			}
			continue
		}
		if inspectErr := inspectStaging(staging, opts); inspectErr != nil {
			cleanup()
			if errors.Is(inspectErr, ErrSymlinkMember) || errors.Is(inspectErr, ErrLimitExceeded) ||
				errors.Is(inspectErr, ErrUnsafePath) {
				return result, inspectErr
			}
			lastErr = inspectErr
			continue
		}
		files, bytes, measureErr := measure(staging)
		if measureErr != nil {
			cleanup()
			return result, measureErr
		}
		if commitErr := commitStaging(staging, absoluteOutput, opts); commitErr != nil {
			cleanup()
			return result, commitErr
		}
		cleanup()
		result.Files, result.Bytes, result.Method = files, bytes, command.name
		return result, nil
	}
	if lastErr == nil {
		return result, ErrNoExtractor
	}
	return result, lastErr
}

type externalCommand struct {
	name string
	args []string
}

// externalCommands builds extractor attempts in preference order. Password
// rounds are tried first for rar/7z because a wrong password simply fails.
func externalCommands(kind, path, outputDir string, passwords []string) []externalCommand {
	var out []externalCommand
	rounds := append([]string{""}, passwords...)
	for _, password := range rounds {
		switch kind {
		case "rar":
			args := []string{"x", "-o+", "-y"}
			if password != "" {
				args = append(args, "-p"+password)
			} else {
				args = append(args, "-p-")
			}
			out = append(out, externalCommand{name: "unrar", args: append(args, "--", path, ensureTrailingSlash(outputDir))})
			out = append(out, externalCommand{name: "7z", args: sevenZipArgs(path, outputDir, password)})
			out = append(out, externalCommand{name: "bsdtar", args: []string{"-x", "-f", path, "-C", outputDir, "--"}})
		case "7z":
			out = append(out, externalCommand{name: "7z", args: sevenZipArgs(path, outputDir, password)})
			out = append(out, externalCommand{name: "bsdtar", args: []string{"-x", "-f", path, "-C", outputDir, "--"}})
		case "zip":
			// archive/zip reports encrypted members as ErrEncrypted and falls
			// back here, so this branch must be capable of unpacking a ZIP.
			out = append(out, externalCommand{name: "7z", args: sevenZipArgs(path, outputDir, password)})
			out = append(out, externalCommand{name: "bsdtar", args: []string{"-x", "-f", path, "-C", outputDir, "--"}})
		}
	}
	return out
}

func sevenZipArgs(path, outputDir, password string) []string {
	args := []string{"x", "-y"}
	if password != "" {
		args = append(args, "-p"+password)
	} else {
		args = append(args, "-p-")
	}
	return append(args, "-o"+outputDir, "--", path)
}

// replaceOutputArgs swaps the final output directory for the staging directory
// in a generated extractor command. Nothing may be written to outputDir until
// the staged tree has passed inspection.
func replaceOutputArgs(args []string, outputDir, staging string) []string {
	out := make([]string, len(args))
	for index, arg := range args {
		switch {
		case arg == "-o"+outputDir:
			out[index] = "-o" + staging
		case arg == outputDir:
			out[index] = staging
		case arg == ensureTrailingSlash(outputDir):
			out[index] = ensureTrailingSlash(staging)
		default:
			out[index] = arg
		}
	}
	return out
}

func ensureTrailingSlash(value string) string {
	if strings.HasSuffix(value, string(filepath.Separator)) {
		return value
	}
	return value + string(filepath.Separator)
}

type externalEntry struct {
	Name    string
	Size    int64
	Symlink bool
}

// listExternal enumerates members without extracting. `7z l -slt` is used
// because it reports names, sizes, attributes, and symlink targets in a stable
// form for every archive type. Passwords are tried in order (the empty string
// means "no password") so an encrypted archive can still be preflighted.
func listExternal(ctx context.Context, path string, passwords []string) ([]externalEntry, string, error) {
	binary, err := exec.LookPath("7z")
	if err != nil {
		binary, err = exec.LookPath("7zz")
		if err != nil {
			return nil, "", ErrNoExtractor
		}
	}
	rounds := append([]string{""}, passwords...)
	var lastErr error
	var lastOutput string
	for _, password := range rounds {
		args := []string{"l", "-slt", "-ba"}
		if password == "" {
			args = append(args, "-p-")
		} else {
			args = append(args, "-p"+password)
		}
		args = append(args, "--", path)
		cmd := exec.CommandContext(ctx, binary, args...)
		output, runErr := cmd.CombinedOutput()
		if runErr == nil {
			return parse7zListing(string(output), path), password, nil
		}
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		lastErr = runErr
		lastOutput = string(output)
	}
	if looksEncrypted(lastOutput) {
		return nil, "", fmt.Errorf("%w: %s", ErrEncrypted, clip(lastOutput, 400))
	}
	return nil, "", fmt.Errorf("list archive members: %w: %s", lastErr, clip(lastOutput, 400))
}

// parse7zListing turns `7z l -slt` blocks into members. The archive's own
// metadata block (Type = 7z/rar/zip and Path = the absolute archive) is skipped.
func parse7zListing(output, archivePath string) []externalEntry {
	var entries []externalEntry
	current := map[string]string{}
	flush := func() {
		name := strings.TrimSpace(current["Path"])
		kind := strings.TrimSpace(current["Type"])
		if name != "" && !samePath(name, archivePath) {
			if kind == "" || kind == "File" || kind == "Directory" {
				size, _ := strconv.ParseInt(strings.TrimSpace(current["Size"]), 10, 64)
				attributes := strings.TrimSpace(current["Attributes"])
				entries = append(entries, externalEntry{
					Name:    name,
					Size:    size,
					Symlink: strings.TrimSpace(current["Symbolic Link"]) != "" || isSymlinkAttributes(attributes),
				})
			}
		}
		current = map[string]string{}
	}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		key, value, ok := strings.Cut(line, " = ")
		if !ok {
			continue
		}
		current[strings.TrimSpace(key)] = value
	}
	flush()
	return entries
}

func samePath(left, right string) bool {
	return filepath.Clean(strings.TrimSpace(left)) == filepath.Clean(strings.TrimSpace(right))
}

func isSymlinkAttributes(attributes string) bool {
	// 7z reports Unix attributes such as "lrwxrwxrwx" for symlinks and
	// "....A"/"D...." for regular files/directories.
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(attributes)), "l")
}

func looksEncrypted(output string) bool {
	lower := strings.ToLower(output)
	for _, marker := range []string{
		"wrong password", "password", "encrypted", "cannot open encrypted",
		"data error in encrypted", "headers error",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// validateNames rejects escaping or oversized member names. It is kept as the
// name-only entry point used by tests and by callers that have no attributes.
func validateNames(names []string, opts Options) error {
	entries := make([]externalEntry, len(names))
	for index, name := range names {
		entries[index] = externalEntry{Name: name}
	}
	return validateEntries(entries, opts)
}

// validateEntries rejects traversal, symlinks, and obviously oversized member
// lists before an external extractor is allowed to run.
func validateEntries(entries []externalEntry, opts Options) error {
	maxFiles := opts.MaxFiles
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFiles
	}
	if len(entries) > maxFiles {
		return ErrLimitExceeded
	}
	maxTotal := opts.MaxTotalBytes
	if maxTotal <= 0 {
		maxTotal = DefaultMaxTotalBytes
	}
	var total int64
	for _, entry := range entries {
		if len(entry.Name) > DefaultMaxNameBytes {
			return ErrLimitExceeded
		}
		if _, err := resolveMember("/", entry.Name); err != nil {
			return err
		}
		if entry.Symlink {
			return ErrSymlinkMember
		}
		if entry.Size > 0 {
			total += entry.Size
			if total > maxTotal {
				return ErrLimitExceeded
			}
		}
	}
	return nil
}

func measure(root string) (int, int64, error) {
	var files int
	var bytes int64
	err := filepath.WalkDir(root, func(_ string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		files++
		bytes += info.Size()
		return nil
	})
	return files, bytes, err
}

func clip(value string, limit int) string {
	value = strings.TrimSpace(value)
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}

// ExitKind maps an extraction error to a stable machine-readable code for
// run history and API responses.
func ExitKind(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrEncrypted):
		return "password_required"
	case errors.Is(err, ErrNoExtractor):
		return "no_extractor"
	case errors.Is(err, ErrSymlinkMember):
		return "symlink_member"
	case errors.Is(err, ErrUnsafePath):
		return "unsafe_path"
	case errors.Is(err, ErrLimitExceeded):
		return "limit_exceeded"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "failed"
	}
}
