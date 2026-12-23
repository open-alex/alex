// Package release is the disk-only handoff between a trusted build node and
// the independent staging supervisor. Nothing here needs model credentials.
package release

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/say"
)

type Intent struct {
	Job     string    `json:"job"`
	Commit  string    `json:"commit"`
	SHA256  string    `json:"sha256"`
	Created time.Time `json:"created_at"`
	// The supervisor is a program of its own and speaks as the device did here.
	Language string `json:"language,omitempty"`
}
type Result struct {
	Intent
	Passed     bool      `json:"passed"`
	RolledBack bool      `json:"rolled_back"`
	Previous   string    `json:"previous"`
	Detail     string    `json:"detail"`
	Finished   time.Time `json:"finished_at"`
}

var jobPattern = regexp.MustCompile(`^job_[0-9A-HJKMNP-TV-Z]{26}$`)
var revisionPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)
var oldTargetPattern = regexp.MustCompile(`^releases/[0-9a-f]{7,64}$`)

func (r Intent) valid() bool {
	_, err := hex.DecodeString(r.SHA256)
	return jobPattern.MatchString(r.Job) && revisionPattern.MatchString(r.Commit) && len(r.SHA256) == 64 && err == nil
}
func rootPath(root string) error {
	real, err := filepath.EvalSymlinks(root)
	if err != nil || real != root || !filepath.IsAbs(root) || filepath.Base(root) != ".alex-staging" {
		return say.Errorf("仅允许独立演练实例")
	}
	return nil
}

func privateDir(root string, parts ...string) (string, error) {
	p := root
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || filepath.Base(part) != part {
			return "", fmt.Errorf("invalid release directory")
		}
		p = filepath.Join(p, part)
		if err := os.Mkdir(p, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		st, err := os.Lstat(p)
		if err != nil || !st.IsDir() {
			return "", fmt.Errorf("untrusted release directory")
		}
	}
	return p, nil
}

func writeJSON(path string, data any) error {
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".receipt-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if _, err = file.Write(raw); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func FileHash(file string) (string, error) {
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("missing or unsafe binary")
	}
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func Submit(root, source string, r Intent) error {
	if err := rootPath(root); err != nil {
		return err
	}
	if !r.valid() {
		return say.Errorf("无效的交付标识")
	}
	actual, err := FileHash(source)
	if err != nil || actual != r.SHA256 {
		return say.Errorf("交付文件校验失败")
	}
	dir, err := privateDir(root, "releases", r.Commit, "bin")
	if err != nil {
		return err
	}
	target := filepath.Join(dir, "alex")
	if _, err = os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		tmp, err := os.CreateTemp(dir, ".install-*")
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(tmp.Name()) }()
		data, err := os.ReadFile(source)
		if err == nil {
			_, err = tmp.Write(data)
		}
		if err == nil {
			err = tmp.Chmod(0700)
		}
		if err == nil {
			err = tmp.Sync()
		}
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		if err = os.Link(tmp.Name(), target); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	if got, e := FileHash(target); e != nil || got != r.SHA256 {
		return say.Errorf("目标版本已存在且内容不同")
	}
	queue, err := privateDir(root, "upgrades", r.Job)
	if err != nil {
		return err
	}
	path := filepath.Join(queue, "intent.json")
	if prev, e := os.ReadFile(path); e == nil {
		var old Intent
		if json.Unmarshal(prev, &old) != nil || old.Job != r.Job || old.Commit != r.Commit || old.SHA256 != r.SHA256 {
			return say.Errorf("重复的交付编号对应不同构建")
		}
		return nil
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	r.Created, r.Language = time.Now().UTC(), say.Language()
	return writeJSON(path, r)
}

func ReadResult(root, job string) (Result, error) {
	var result Result
	if !jobPattern.MatchString(job) {
		return result, fmt.Errorf("invalid job ID")
	}
	raw, err := os.ReadFile(filepath.Join(root, "upgrades", job, "result.json"))
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(raw, &result)
	if err != nil || !result.valid() || result.Job != job || strings.TrimSpace(result.Detail) == "" {
		return result, fmt.Errorf("invalid release receipt")
	}
	return result, nil
}
