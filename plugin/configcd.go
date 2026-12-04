package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// configCD is what each build stage finds on its config CD: the guest
// scripts, the downloads they install, small value files, stage.txt
// naming the stage, and (on the first stage) the Windows answer file.
type configCD struct {
	Files          []string          // local paths, copied under their base name
	Downloads      map[string]string // name on the CD -> local path
	Values         map[string]string // name on the CD -> content (a newline is added)
	AnswerFile     string
	AnswerFileVars map[string]string
}

var placeholder = regexp.MustCompile(`@[A-Z_]+@`)

// stage fills dir with the config CD contents for one stage.
func (cd configCD) stage(dir, stage string, withAnswerFile bool) error {
	for _, f := range cd.Files {
		if err := copyFile(f, filepath.Join(dir, filepath.Base(f))); err != nil {
			return err
		}
	}
	for name, src := range cd.Downloads {
		if err := copyFile(src, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	values := map[string]string{"stage.txt": stage}
	for k, v := range cd.Values {
		values[k] = v
	}
	for name, v := range values {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o644); err != nil {
			return err
		}
	}
	if !withAnswerFile {
		return nil
	}
	tmpl, err := os.ReadFile(cd.AnswerFile)
	if err != nil {
		return err
	}
	pw, err := oneTimePassword()
	if err != nil {
		return err
	}
	text := strings.ReplaceAll(string(tmpl), "@ADMIN_PASSWORD@", pw)
	for k, v := range cd.AnswerFileVars {
		text = strings.ReplaceAll(text, "@"+k+"@", v)
	}
	if left := placeholder.FindString(text); left != "" {
		return fmt.Errorf("answer file %s: no value for %s (set it in answer_file_vars)", cd.AnswerFile, left)
	}
	// Holds the one-time build password: readable by the owner only. The
	// staging dir is removed once the CD is written.
	return os.WriteFile(filepath.Join(dir, filepath.Base(cd.AnswerFile)), []byte(text), 0o600)
}

// oneTimePassword returns a random password that meets Windows'
// complexity rules. It is used only for the build's one-time autologon
// and is never stored outside the build's config CD.
func oneTimePassword() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "Aa1!" + hex.EncodeToString(b), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
