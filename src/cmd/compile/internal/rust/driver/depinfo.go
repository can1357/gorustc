package driver

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
)

// writeDepInfo writes a Makefile-style dependency file in the format of
// rustc_interface::passes::write_out_deps, which cargo parses: one rule per
// output naming every input, a phony rule per input, `# env-dep:` comments
// for environment variables read at compile time, and, when checksumAlgo is
// set, `# checksum:` comments with each input's length and hash.
//
// path and relative source paths are resolved against wd for I/O; the file
// mentions paths as given.
func writeDepInfo(path, wd string, outputs []string, src *CrateSources, getenv func(string) (string, bool), checksumAlgo string) error {
	fsPath := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(wd, p)
	}
	files := make([]string, len(src.Files))
	for i, f := range src.Files {
		files[i] = escapeDepFilename(f)
	}
	var b strings.Builder
	joined := strings.Join(files, " ")
	for _, o := range outputs {
		b.WriteString(o)
		b.WriteString(": ")
		b.WriteString(joined)
		b.WriteString("\n\n")
	}
	for _, f := range files {
		b.WriteString(f)
		b.WriteString(":\n")
	}
	if len(src.EnvDeps) > 0 {
		b.WriteString("\n")
		for _, k := range src.EnvDeps {
			b.WriteString("# env-dep:")
			b.WriteString(escapeDepEnv(k))
			if v, ok := getenv(k); ok {
				b.WriteString("=")
				b.WriteString(escapeDepEnv(v))
			}
			b.WriteString("\n")
		}
	}
	if checksumAlgo != "" {
		for i, f := range src.Files {
			data, err := os.ReadFile(fsPath(f))
			if err != nil {
				return err
			}
			b.WriteString("# checksum:")
			b.WriteString(checksumAlgo)
			b.WriteString("=")
			b.WriteString(sourceChecksum(checksumAlgo, data))
			b.WriteString(" file_len:")
			b.WriteString(strconv.Itoa(len(data)))
			b.WriteString(" ")
			b.WriteString(files[i])
			b.WriteString("\n")
		}
	}
	return writeFileAtomic(fsPath(path), []byte(b.String()))
}

// sourceChecksum hashes data with one of rustc's SourceFileHashAlgorithms.
func sourceChecksum(algo string, data []byte) string {
	switch algo {
	case "md5":
		s := md5.Sum(data)
		return hex.EncodeToString(s[:])
	case "sha1":
		s := sha1.Sum(data)
		return hex.EncodeToString(s[:])
	case "sha256":
		s := sha256.Sum256(data)
		return hex.EncodeToString(s[:])
	case "blake3":
		s := blake3Sum256(data)
		return hex.EncodeToString(s[:])
	}
	base.Bugf("driver: unknown checksum algorithm %s", algo)
	return ""
}

// escapeDepFilename ports escape_dep_filename: only spaces are escaped.
func escapeDepFilename(f string) string { return strings.ReplaceAll(f, " ", `\ `) }

// escapeDepEnv ports escape_dep_env.
func escapeDepEnv(s string) string {
	r := strings.NewReplacer("\n", `\n`, "\r", `\r`, `\`, `\\`)
	return r.Replace(s)
}

// depInfoSources turns what the root crate's expansion recorded into
// writeDepInfo's inputs: the files, and an environment lookup returning the
// values the expansion saw (not the current environment). It returns nil
// when nothing was recorded (no eager phase ran in this process).
func depInfoSources(di *session.DepInfo) (*CrateSources, func(string) (string, bool)) {
	if di == nil {
		return nil, nil
	}
	src := &CrateSources{Files: di.Files}
	env := make(map[string]session.EnvDep, len(di.Env))
	for _, e := range di.Env {
		src.EnvDeps = append(src.EnvDeps, e.Name)
		env[e.Name] = e
	}
	return src, func(k string) (string, bool) {
		e, ok := env[k]
		return e.Value, ok && e.Set
	}
}
