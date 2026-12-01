package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const answerTemplate = `<unattend>
  <Path>D:\viostor\@WIN_DRV@\amd64</Path>
  <AdministratorPassword><Value>@ADMIN_PASSWORD@</Value></AdministratorPassword>
  <Password><Value>@ADMIN_PASSWORD@</Value></Password>
</unattend>`

func cdFixture(t *testing.T) (configCD, string) {
	t.Helper()
	src := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(src, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	return configCD{
		Files:          []string{write("meda-setup.ps1", "Log 'hi'")},
		Downloads:      map[string]string{"go.zip": write("cache-123abc", "zipdata")},
		Values:         map[string]string{"win-drv.txt": "2k25"},
		AnswerFile:     write("autounattend.xml", answerTemplate),
		AnswerFileVars: map[string]string{"WIN_DRV": "2k25"},
	}, src
}

func TestConfigCDHoldsStageFilesAndValues(t *testing.T) {
	cd, _ := cdFixture(t)
	dir := t.TempDir()
	if err := cd.stage(dir, "configure", false); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"stage.txt":      "configure\n",
		"win-drv.txt":    "2k25\n",
		"meda-setup.ps1": "Log 'hi'",
		"go.zip":         "zipdata",
	} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q (%v), want %q", name, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "autounattend.xml")); err == nil {
		t.Error("answer file must only be on stages that ask for it")
	}
}

func TestConfigCDAnswerFileGetsAFreshStrongPassword(t *testing.T) {
	cd, _ := cdFixture(t)
	read := func() string {
		dir := t.TempDir()
		if err := cd.stage(dir, "prepare", true); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, "autounattend.xml"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	a, b := read(), read()
	if strings.Contains(a, "@") {
		t.Fatalf("placeholders left:\n%s", a)
	}
	if !strings.Contains(a, `D:\viostor\2k25\amd64`) {
		t.Fatalf("answer_file_vars not applied:\n%s", a)
	}
	pw := regexp.MustCompile(`<Value>([^<]+)</Value>`).FindAllStringSubmatch(a, -1)
	if len(pw) != 2 || pw[0][1] != pw[1][1] {
		t.Fatalf("both password fields must hold the same password: %v", pw)
	}
	// Windows complexity: upper, lower, digit, symbol; and long.
	p := pw[0][1]
	for _, class := range []string{`[A-Z]`, `[a-z]`, `[0-9]`, `[^A-Za-z0-9]`} {
		if !regexp.MustCompile(class).MatchString(p) {
			t.Errorf("password %q lacks %s", p, class)
		}
	}
	if len(p) < 20 {
		t.Errorf("password %q too short", p)
	}
	if a == b {
		t.Error("every build must get a new password")
	}
}

func TestConfigCDRefusesUnknownPlaceholder(t *testing.T) {
	cd, _ := cdFixture(t)
	cd.AnswerFileVars = nil
	err := cd.stage(t.TempDir(), "prepare", true)
	if err == nil || !strings.Contains(err.Error(), "@WIN_DRV@") {
		t.Fatalf("an unfilled placeholder must fail the build, got %v", err)
	}
}
