// Package say puts what Alex says itself into the owner's language: notices,
// errors and Feishu cards. The code keeps the Chinese sentence, en.json has the
// English one. Alex has one owner, so one process speaks one language.
//
// Prompts for the model, stored history and the owner's own words stay as they are.
package say

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
)

//go:embed en.json
var raw []byte

var (
	inEnglish atomic.Bool
	english   = sync.OnceValue(func() (m map[string]string) {
		if err := json.Unmarshal(raw, &m); err != nil {
			panic("say: en.json: " + err.Error())
		}
		return
	})
)

// Use switches the language: "en", or anything else for Chinese.
func Use(language string) { inEnglish.Store(language == "en") }

// Language is what Use was given: "en", or empty for Chinese.
func Language() string {
	if inEnglish.Load() {
		return "en"
	}
	return ""
}

func in(zh string) string {
	if inEnglish.Load() {
		if en := english()[zh]; en != "" {
			return en
		}
	}
	return zh
}

// T is fmt.Sprintf with the format in the owner's language. Without args the
// sentence is taken as it stands, so a bare % is fine.
func T(zh string, args ...any) string {
	if len(args) == 0 {
		return in(zh)
	}
	return fmt.Sprintf(in(zh), args...)
}

// Is tells whether text is this sentence, in whichever language it was said.
// For our own words that are stored and have to be known again.
func Is(text, zh string) bool { return text == zh || text != "" && text == english()[zh] }

// Later marks a sentence kept in a table, so that it gets its English too. Say
// it with T when it is needed.
func Later(zh string) string { return zh }

// Errorf is fmt.Errorf. The language is chosen when the error is read, so an
// error kept in a package variable follows a later switch too.
func Errorf(zh string, args ...any) error { return &problem{zh, args} }

// Ours tells whether an error is a sentence of ours, so the owner can read it as
// it is.
func Ours(err error) bool {
	var p *problem
	return errors.As(err, &p)
}

type problem struct {
	zh   string
	args []any
}

func (p *problem) Error() string {
	if len(p.args) == 0 {
		return in(p.zh)
	}
	return fmt.Errorf(in(p.zh), p.args...).Error()
}

func (p *problem) Unwrap() error {
	if len(p.args) == 0 {
		return nil
	}
	return errors.Unwrap(fmt.Errorf(p.zh, p.args...))
}
