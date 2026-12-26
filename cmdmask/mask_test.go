package cmdmask

import (
	"math/rand"
	"strings"
	"testing"
)

// v is the made-up value every form carries; no part of it may survive.
const v = "Zq7xMadeUp99"

// forms holds every form of the design, section 4. Each contains v, or a value
// built on it for the shapes that are known by themselves.
var forms = []string{
	"tool --password " + v,
	"tool --passwd=" + v,
	"tool --pwd:" + v,
	"tool /passphrase:" + v,
	"tool --token " + v,
	"tool -ClientSecret " + v,
	"tool --apikey=" + v,
	"tool --api-key " + v,
	"tool api_key=" + v,
	"tool --credential " + v,
	"tool --auth " + v,
	"tool --private-key " + v,
	"tool --access-key=" + v,
	"tool --pass " + v,
	"tool --key=" + v,
	"tool /pw:" + v,
	`tool --password "` + v + ` two"`,
	"tool --password='" + v + " two'",
	"set MY_TOKEN=" + v,
	`set "MY_TOKEN=` + v + ` two"`,
	"set PASSWORD=a " + v + " && dir",
	"$env:API_KEY='" + v + "'",
	`pwsh -c "$env:API_KEY = '` + v + `'"`,
	`curl -H "Authorization: Bearer ` + v + `" https://example.invalid/`,
	"curl -H Authorization:" + v,
	"tool Bearer " + v,
	"tool Basic " + v + "==",
	"git clone https://user:" + v + "@example.invalid/r.git",
	`app "Server=db;User=a;Password=` + v + ` two;Timeout=5"`,
	"curl https://example.invalid/?a=1&token=" + v + "&b=2",
	"tool ghp_" + v,
	"tool gho_" + v,
	"tool github_pat_" + v,
	"tool sk-" + v,
	"tool xoxb-" + v,
	"tool AKIA" + v,
	"tool AIza" + v,
	"tool eyJhbGci." + v + ".sig",
	`tool "-----BEGIN PRIVATE KEY----- ` + v + `"`,
	"powershell.exe -NoProfile -EncodedCommand " + v,
	"pwsh -enc " + v,
	"powershell -e " + v,
	"powershell /ec " + v,
	"mysql -u root -p" + v,
	"mysqldump -p " + v + " db",
	"sshpass -p " + v + " ssh host",
	"7z a x.7z -p" + v + " dir",
	"rar a -hp" + v + " x.rar dir",
	`psexec \\pc -u a -p ` + v + " cmd",
	`net use Z: \\srv\share ` + v + " /user:a",
	`cmd /c "mysql -p` + v + `"`,
	`C:\x\filedo.exe D:\a.txt secure ` + v,
	"filedo fdsec verify c.fd-sec " + v,
	"filedo vd mount c.vhdx " + v,
	`filedo backup D:\src to D:\bak p:` + v,
	"filedo fdsec extract c.fd-sec --entry " + v,
	`filedo chain --step "a.txt secure ` + v + `"`,
	"tool p:" + v,
	`filedo a.txt secure ">` + v + `"`,
	"filedo query past processes --text " + v,
	`"C:\Program Files\FileDO\filedo.exe" --json Query Past processes --last 1h --TEXT=` + v + " --limit 5",
	`filedo.exe query past processes "--text=` + v + ` two"`,
	`filedo.exe query past processes --text ">` + v + ` two" --name a.exe`,
	"filedo query past processes --text --" + v,
	`cmd /c "filedo query past processes --text ` + v + `"`,
	`pwsh -c "& 'C:\x\filedo.exe' query past processes --text '` + v + ` two' --json"`,
}

func TestMaskHidesEveryForm(t *testing.T) {
	for _, in := range forms {
		got := Mask(in)
		if strings.Contains(got, v) || !strings.Contains(got, mark) {
			t.Errorf("Mask(%q) = %q", in, got)
		}
		if again := Mask(got); again != got {
			t.Errorf("Mask is not stable on %q: %q then %q", in, got, again)
		}
	}
}

func TestMaskKeepsTheName(t *testing.T) {
	for in, want := range map[string]string{
		"tool --password abc --verbose":                          "tool --password *** --verbose",
		"git clone https://bob:abc@example.invalid/":             "git clone https://bob:***@example.invalid/",
		`tool "Password=abc;Server=x"`:                           `tool "Password=***;Server=x"`,
		"filedo a.txt secure abc > out.txt":                      "filedo a.txt secure *** > out.txt",
		"filedo a.txt secure abc":                                "filedo a.txt secure ***",
		"filedo query past processes --text secure --name a.exe": "filedo query past processes --text *** --name a.exe",
	} {
		if got := Mask(in); got != want {
			t.Errorf("Mask(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMaskLeavesOrdinaryLines(t *testing.T) {
	for _, in := range []string{
		"",
		`gcc -O2 -DVERSION=1 -pthread -I"C:\inc dir" -o a.exe main.c`,
		`cl.exe /nologo /c /Fo:out\ main.cpp`,
		"go build -ldflags=-s ./cmd/filedo",
		`git log --author="A Person" --oneline -n 5`,
		`git commit -m "fix password handling"`,
		`chrome.exe --user-data-dir="C:\p q" --remote-debugging-port=9222 https://example.invalid/?q=1&x=2`,
		"tool --keyboard us --tokenize input.txt",
		"ssh -p 22 host",
		"mkdir -p a/b/c",
		"grep -e pattern file",
		"docker login --password-stdin",
		`copy p:\dir\a.txt P:/b`,
		`filedo D:\data info`,
		`filedo D:\a.txt info --text`,
		"filedo write-text a.txt --text hello",
		"filedo query past processes --name a.exe --last 2h",
		"tool query past --text hello",
		`net use Z: \\srv\share /persistent:no`,
		"code task-runner-configuration.json",
		`echo "unclosed`,
	} {
		if got := Mask(in); got != in {
			t.Errorf("Mask(%q) = %q, want it unchanged", in, got)
		}
	}
}

func TestMaskCutQuotedValue(t *testing.T) {
	for _, head := range []string{
		`tool --password "`, `tool --token='`, `set "TOKEN=`, `$env:SECRET='`,
		`curl -H "Authorization: Bearer `, `app "Password=`, `filedo a.txt secure "`, `mysql -p"`,
		`cmd /c "tool --password `,
	} {
		in := head + v + " and more"
		if got := Mask(in); strings.Contains(got, v) || strings.Contains(got, "more") {
			t.Errorf("Mask(%q) = %q", in, got)
		}
	}
}

func TestMaskRandomJoinings(t *testing.T) {
	r := rand.New(rand.NewSource(984))
	filler := []string{"a.txt", "-v", `"two words"`, "&&", "|", `C:\d\`, "-o", "x=1", ";"}
	for n := 0; n < 10000; n++ {
		var parts []string
		for i := r.Intn(4) + 1; i > 0; i-- {
			if r.Intn(2) == 0 {
				parts = append(parts, filler[r.Intn(len(filler))])
			}
			parts = append(parts, forms[r.Intn(len(forms))])
		}
		in := strings.Join(parts, " ")
		got := Mask(in)
		if strings.Contains(got, v) {
			t.Fatalf("Mask(%q) = %q", in, got)
		}
		if again := Mask(got); again != got {
			t.Fatalf("Mask is not stable on %q: %q then %q", in, got, again)
		}
		// A cut at any place must not panic.
		Mask(in[:r.Intn(len(in)+1)])
	}
}
