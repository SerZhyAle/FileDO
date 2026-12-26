package regread

import (
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestReadsWhatTheRegistryPackageWrites(t *testing.T) {
	path := `Software\SZA-Test-regread-` + t.Name()
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.DeleteKey(registry.CURRENT_USER, path)
	defer k.Close()
	texts := map[string]string{"short": `C:\a.exe`, "empty": "", "long": strings.Repeat(`folder\`, 200) + "файл.exe"}
	for name, v := range texts {
		if err := k.SetStringValue(name, v); err != nil {
			t.Fatal(err)
		}
	}
	_ = k.SetDWordValue("number", 7)
	_ = k.SetExpandStringValue("expand", "%TEMP%")

	r, err := OpenUser(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for name, want := range texts {
		if got, err := r.String(name); err != nil || got != want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	if n, err := r.Uint32("number"); err != nil || n != 7 {
		t.Errorf("number: %d, %v", n, err)
	}
	for _, name := range []string{"number", "expand", "none"} {
		if v, err := r.String(name); err == nil {
			t.Errorf("String(%s) = %q, want an error", name, v)
		}
	}
	if _, err := r.Uint32("short"); err == nil {
		t.Error("a text was read as a number")
	}
	if _, err := OpenUser(path + "-none"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing key: %v", err)
	}
}
