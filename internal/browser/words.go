package browser

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1" // #nosec G505 -- how Chrome makes its key
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/say"
)

// Login is a name and a password that a browser fills in at a site.
type Login struct {
	URL      string `json:"url"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

// askedFor is how long he has to allow it at the device. His page waits as well.
const askedFor = 80 * time.Second

var (
	errNotAllowed = say.Errorf("没有在那台设备上允许读取密码")
	errNoWords    = say.Errorf("这个浏览器存的密码取不出来")
)

// atHome says whether this is the home of the one who runs it. In a trial it is another.
func atHome() bool {
	me, err := user.Current()
	home, _ := os.UserHomeDir()
	return err == nil && home == me.HomeDir
}

func loginsOf(profile string) []string {
	return []string{filepath.Join(profile, "Login Data"), filepath.Join(profile, "Login Data For Account")}
}

// secretOf is what his browser shuts passwords with. The system asks him for it there.
func secretOf(ctx context.Context, b his) (secret string, rounds int, err error) {
	switch {
	case !atHome():
		return "mock_password", 1003, nil
	case runtime.GOOS != "darwin":
		return "", 0, errNoWords
	}
	name := b.name
	if b.id == "chrome" {
		name = "Chrome"
	}
	ctx, cancel := context.WithTimeout(ctx, askedFor)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-w", "-s", name+" Safe Storage").Output() // #nosec G204 -- a name from the list above
	if err != nil {
		return "", 0, errNotAllowed
	}
	return strings.TrimSpace(string(out)), 1003, nil
}

// takeLogins reads the passwords of the chosen sites and of no other.
func takeLogins(ctx context.Context, b his, profile string, chosen func(host string) bool) ([]Login, error) {
	type shut struct {
		Login
		value []byte
	}
	var found []shut
	for _, path := range loginsOf(profile) {
		err := reading(ctx, path, func(db *sql.DB) error {
			rows, err := db.QueryContext(ctx, "SELECT origin_url, username_value, password_value FROM logins WHERE blacklisted_by_user = 0 AND origin_url LIKE 'http%'")
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var one shut
				if err = rows.Scan(&one.URL, &one.Name, &one.value); err != nil {
					return err
				}
				if chosen(hostOf(one.URL)) && len(one.value) > 0 {
					found = append(found, one)
				}
			}
			return rows.Err()
		})
		if err != nil {
			return nil, err
		}
	}
	if len(found) == 0 {
		return nil, nil
	}
	// What newer versions of Chrome shut in another way is not asked for: he would have to
	// allow it at the device, for nothing.
	if !slices.ContainsFunc(found, func(one shut) bool { return bytes.HasPrefix(one.value, []byte("v10")) }) {
		return nil, errNoWords
	}
	secret, rounds, err := secretOf(ctx, b)
	if err != nil {
		return nil, err
	}
	key, err := pbkdf2.Key(sha1.New, secret, []byte("saltysalt"), rounds, 16)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	var all []Login
	for _, one := range found {
		if one.Password = opened(block, one.value); one.Password != "" {
			all = append(all, one.Login)
		}
	}
	if len(all) == 0 {
		return nil, errNoWords
	}
	return all, nil
}

// opened is what Chrome shut on a Mac, or "".
func opened(block cipher.Block, value []byte) string {
	value, ok := bytes.CutPrefix(value, []byte("v10"))
	if !ok || len(value) == 0 || len(value)%aes.BlockSize != 0 {
		return ""
	}
	out := make([]byte, len(value))
	cipher.NewCBCDecrypter(block, bytes.Repeat([]byte(" "), aes.BlockSize)).CryptBlocks(out, value)
	n := int(out[len(out)-1])
	if n == 0 || n > aes.BlockSize || !bytes.Equal(out[len(out)-n:], bytes.Repeat([]byte{byte(n)}, n)) {
		return ""
	}
	return string(out[:len(out)-n])
}

// putLogins has the browser keep them. Only its own page for passwords can do that, and
// no conversation gets to see that page.
func (k *keeper) putLogins(all []Login) error {
	k.mu.Lock()
	k.making++
	k.mu.Unlock()
	got := make(chan message, 1)
	k.chrome.send("", "Target.createTarget", map[string]any{"url": passwordPage, "newWindow": true, "background": true}, func(m message) {
		k.made(nil, m)
		got <- m
	})
	var at target
	var s struct {
		Session string `json:"sessionId"`
	}
	m := <-got
	if m.Error != nil || json.Unmarshal(m.Result, &at) != nil {
		return errors.New("no page for passwords")
	}
	defer k.chrome.send("", "Target.closeTarget", map[string]any{"targetId": at.ID}, nil)
	if err := k.chrome.ask("", "Target.attachToTarget", map[string]any{"targetId": at.ID, "flatten": true}, &s); err != nil {
		return err
	}
	list, _ := json.Marshal(all)
	var said struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		err := k.chrome.ask(s.Session, "Runtime.evaluate", map[string]any{"awaitPromise": true, "returnByValue": true, "expression": `(async (all) => {
  if (document.readyState !== "complete" || !globalThis.chrome?.passwordsPrivate) return "";
  const its = chrome.passwordsPrivate, groups = await its.getCredentialGroups();
  for (const { url, name, password } of all) {
    const host = new URL(url).origin;
    for (const old of groups.flatMap((it) => it.entries))
      if (old.username === name && old.affiliatedDomains.some((it) => { try { return new URL(it.url).origin === host } catch { return false } })) its.removeCredential(old.id, old.storedIn);
    await its.addPassword({ url, username: name, password, note: "", useAccountStore: false });
  }
  return "done";
})(` + string(list) + `).catch(() => "failed")`}, &said)
		switch {
		case err != nil || said.Result.Value == "failed":
			return errors.New("the browser did not keep the passwords")
		case said.Result.Value == "done":
			return nil
		case time.Now().After(end):
			return errors.New("the page for passwords did not open")
		}
	}
}

const passwordPage = "chrome://password-manager/passwords"

// inside says whether an address leads into the browser itself, where its settings and
// what it keeps for him are.
func inside(address string) bool {
	scheme, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(address)), ":")
	return strings.HasPrefix(scheme, "chrome") || scheme == "devtools" || scheme == "view-source"
}
