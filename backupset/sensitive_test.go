package backupset

import "testing"

func TestDetectSecretPatternsAndAllowlist(t *testing.T) {
	secrets := []struct {
		full string
		rel  string
	}{
		{`C:\app\.env`, ".env"},
		{`C:\app\.env.local`, ".env.local"},
		{`C:\app\.ENV.PRODUCTION`, ".ENV.PRODUCTION"},
		{`C:\app\tls\server.pem`, "tls/server.pem"},
		{`C:\app\tls\priv.key`, "tls/priv.key"},
		{`C:\app\cert.p12`, "cert.p12"},
		{`C:\app\cert.pfx`, "cert.pfx"},
		{`C:\app\app.jks`, "app.jks"},
		{`C:\app\app.keystore`, "app.keystore"},
		{`C:\app\vault.kdbx`, "vault.kdbx"},
		{`C:\app\id.ppk`, "id.ppk"},
		{`C:\app\vpn.ovpn`, "vpn.ovpn"},
		{`C:\app\archive.fd-key`, "archive.fd-key"},
		{`C:\ssh\id_rsa`, "id_rsa"},
		{`C:\ssh\id_ed25519`, "id_ed25519"},
		{`C:\ssh\id_ecdsa`, "id_ecdsa"},
		{`C:\ssh\id_dsa`, "id_dsa"},
		{`C:\home\.netrc`, ".netrc"},
		{`C:\home\_netrc`, "_netrc"},
		{`C:\home\.npmrc`, ".npmrc"},
		{`C:\home\.pypirc`, ".pypirc"},
		{`C:\home\.dockercfg`, ".dockercfg"},
		{`C:\home\.git-credentials`, ".git-credentials"},
		{`C:\app\credentials.json`, "credentials.json"},
		{`C:\app\my_secret_cfg.json`, "my_secret_cfg.json"},
		{`C:\app\oauth-token.json`, "oauth-token.json"},
		{`C:\app\service-account-prod.json`, "service-account-prod.json"},
		{`C:\Users\alice\.aws\credentials`, ".aws/credentials"},
		{`C:\Users\alice\.aws\credentials`, "credentials"},
		{`C:\Users\alice\.kube\config`, ".kube/config"},
		{`C:\Users\alice\.kube\config`, "config"},
		{`C:\app\master.key`, "master.key"},
		{`C:\app\appsettings.secrets.json`, "appsettings.secrets.json"},
		{`C:\app\secrets.json`, "secrets.json"},
		{`C:\app\secrets.yaml`, "secrets.yaml"},
		{`C:\app\secrets.yml`, "secrets.yml"},
		{`C:\app\secrets.toml`, "secrets.toml"},
	}
	for _, tc := range secrets {
		rule, ok := DetectSecret(tc.full, tc.rel)
		if !ok || rule == "" {
			t.Errorf("DetectSecret(%q, %q) = (%q, %v), want secret match", tc.full, tc.rel, rule, ok)
		}
	}

	safe := []struct {
		full string
		rel  string
	}{
		{`C:\app\.env.example`, ".env.example"},
		{`C:\app\.env.sample`, ".env.sample"},
		{`C:\app\.env.template`, ".env.template"},
		{`C:\ssh\id_rsa.pub`, "id_rsa.pub"},
		{`C:\app\readme.md`, "readme.md"},
		{`C:\app\config.json`, "config.json"},
		{`C:\app\credentials.txt`, "credentials.txt"},
		{`C:\app\other\credentials`, "other/credentials"},
		{`C:\app\other\config`, "other/config"},
		{`C:\app\environment.ts`, "environment.ts"},
	}
	for _, tc := range safe {
		if rule, ok := DetectSecret(tc.full, tc.rel); ok {
			t.Errorf("DetectSecret(%q, %q) unexpectedly matched rule %q", tc.full, tc.rel, rule)
		}
	}
}

func TestSecretScreenerOptIn(t *testing.T) {
	sc := NewSecretScreener([]string{
		`C:\projA\.env`,
		`sub/api-token.json`,
		`master.key`,
	})

	cases := []struct {
		full string
		rel  string
		want bool
	}{
		{`C:\ProjA\.env`, ".env", true},
		{`C:\ProjB\.env`, ".env", false},
		{`C:\projB\sub\api-token.json`, "sub/api-token.json", true},
		{`C:\projB\other\sub\api-token.json`, "other/sub/api-token.json", false},
		{`C:\projB\deep\master.key`, "deep/master.key", true},
		{`C:\projB\deep\other.key`, "deep/other.key", false},
	}
	for _, tc := range cases {
		_, got := sc.IsIncluded(tc.full, tc.rel)
		if got != tc.want {
			t.Errorf("IsIncluded(%q, %q) = %v, want %v", tc.full, tc.rel, got, tc.want)
		}
	}
}
