package protocol

import "testing"

// A file goes by its name. What is only about credentials is committed like the rest.
func TestTheNamesOfCredentials(t *testing.T) {
	for _, name := range []string{".env", ".env.local", ".env.example.local", ".envrc", "prod.env", "deploy/Staging.env", "credentials", "credentials.json", "aws/credentials.csv", "client_secret_1.apps.googleusercontent.com.json",
		"id_rsa", "id_ecdsa", "id_ed25519", "ca/server.pem", "tls.key", "sign.p12", "sign.pfx", "login.ppk", "all.kdbx", ".gitmodules", ".codex/config.toml", ".claude/settings.json"} {
		if !Private(name) {
			t.Errorf("%s goes by", name)
		}
	}
	for _, name := range []string{"example.env", "deploy/app.sample.env", ".env.example", "web/.env.local.example", ".env.sample", "env.go", "environment.ts", "vite-env.d.ts", "credentials.go", "credentials_test.go", "docs/credentials.md", "credentials.yml.enc", "client_secret.go",
		"id_rsa.pub", "id_rsa.go", "tokens.json", "secrets.go", "keys.json", "monkey", "keyboard.tsx", "pem.go", ".gitignore", ".github/workflows/ci.yml", "package.json"} {
		if Private(name) {
			t.Errorf("%s is held back", name)
		}
	}
}
