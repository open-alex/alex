package protocol

import (
	"os"
	"regexp"
	"strings"
)

var secrets = func() []*regexp.Regexp {
	// How a secret is named, and how it is written after its name. What is quoted
	// goes as a whole and leaves its quote standing. Only ASCII counts as a secret,
	// so a sentence or a label about passwords stays readable.
	const (
		named  = `(?:密码|口令|密钥|私钥|令牌|验证码)`
		marker = `(?:passwords?|passwd|passphrase|pwd|secret|token|credentials?|(?:api|access|private|secret|account)[ _-]?key|(?-i:[a-z]Pass|_pass|_PASS))`
		short  = `(?-i:\b[Pp]ass)` // in code about tests this is mostly another word
		word   = `(?:[!#-&(-\[\]-_a-~]|\\[^\s"'])`
		// The first character tells an opening quote from one that ends a string.
		first  = `[!#-&(*\-./\w<-@\[^{~]`
		quoted = `(\\")` + first + `(?:[ !#-\[\]-~]|\\[ !#-~]){3,}|(")` + first + `(?:[ !#-\[\]-~]|\\[ -~]){3,}|(')` + first + `[ -&(-~]{3,}|(` + "`" + `)` + first + `[ -_a-~]{3,}|([“「『])[ -~]{4,}`
		// A plain word after "is" is mostly just a word: "the token is expired".
		telling = `[!-/:-?A-Z\[-_a-~]*[0-9@#$%^&+]` + word + `{2,}|[!-/:-?A-Z\[-_a-~]{3,}[0-9@#$%^&+]` + word + `*`
		arg     = `(?:` + quoted + `|` + word + `(?:` + word + `|"[^"\n]*"|'[^'\n]*'){3,})`
		becomes = `(?:改成|改为|换成|换为|变成|设成|设为|设置成|设置为)`
		now     = `(?:(?:现在|已经|先|就|都|也|还)\s*)?`
		aside   = `\\?["'` + "`" + `]?(?:\s*[（(][^()（）\n]{1,20}[)）])?\s*`
		is      = `(?:[:=：]|:=|={2,3}|!==?|=>)\s*`
	)
	var rules []*regexp.Regexp
	for _, rule := range []string{
		`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|\z)`,
		`\b(?:gh[oprsu]_|github_pat_|glpat-|xox[a-z]-|xapp-|AKIA|ASIA|AIza|[rs]k_(?:live|test)_|AGE-SECRET-KEY-)[\w-]{10,}|\b(?:npm|hf)_[A-Za-z0-9]{16,}|\beyJ[\w-]{8,}\.[\w-]{8,}(?:\.[\w-]*)?`,
		`((?:\bhooks\.slack\.com/[a-z]+|/open-apis/bot(?:/v2)?/hook|/api/webhooks/\d+)/)[^\s"'<>)]+`,
		`(?i)([?&](?:key|(?:[\w-]*-)?sig(?:n(?:ature)?)?)=)[^\s"'<>&#]{4,}`,
		// Up to the last @, and across a slash unless what comes first is a port.
		`(://[^\s/:@]*:)(?:[^\s/]+|[^\s/]*[^\s/0-9][^\s/]*/[^\s@"'<>]*)(@)`,
		`(?i)(authorization["']?\s*[:=]\s*["']?(?:basic|bearer|token)?\s*)[^\s"']{6,}`,
		`(?i)(\b(?:set-)?cookie["']?\s*(?:[:=：是]|\bis\b)\s*["']?)[^\s=;"']+=[^"'\r\n]+`,

		`(?i)((?:` + named + `|` + marker + `|` + short + `)` + aside + is + `)(?:` + quoted + `)`,
		`(?i)(` + marker + aside + `[:=：]\s*\\?["'` + "`" + `]?)` + word + `{4,}`,
		`(` + short + aside + `[:=：]\s*)(?:` + telling + `)`,
		`(\bPASS=)` + word + `{4,}`,
		`(?i)(<` + marker + `>)[^<\s][^<]*`,
		`(?im)((?:^|[\s"'` + "`" + `(])--?(?:\w+-)*(?:` + marker + `|` + short + `)\s+)` + arg,

		`(?i)((?:` + named + `|` + marker + `)\s*从\s*)` + word + `{4,}(\s*` + becomes + `\s*)` + word + `{4,}`,
		`(` + named + aside + now + `(?:(?:是|为|` + becomes + `)\s*)?[:=：]?\s*)(?:` + quoted + `|` + word + `{4,}(?:\s*/\s*` + word + `+)?)`,
		`(?i)((?:` + named + `|` + marker + `)\s*` + now + `(?:是|为|用|填|` + becomes + `|\b(?:is|is now|was|to)\s)\s*[:：]?\s*)(?:` + quoted + `|` + telling + `)`,

		`(\bcurl\b(?:[^\n\\]|\\\n|\\.)*?\s(?:-[a-zA-Z]*u\s*|--(?:proxy-)?user[\s=]+))` + arg,
		`(\bcurl\b(?:[^\n\\]|\\\n|\\.)*?\s(?:-[a-zA-Z]*b\s*|--cookie[\s=]+))` + arg,
		`(\b(?:mysql|mysqldump|mysqladmin|mariadb|mariadb-dump)\b[^\n]*?\s-p)` + arg,
		`(\b(?:sshpass|login)\b[^\n]*?\s-p\s*)` + arg,
		`(\bredis-cli\b[^\n]*?\s-a\s*)` + arg,
		`(\bmachine\s+\S+\s+(?:(?:login|account)\s+\S+\s+)*password\s+)\S+`,
	} {
		rules = append(rules, regexp.MustCompile(rule))
	}
	return rules
}()

// Scrub takes the secrets out of a text that goes to another program, or to the
// owner's screen.
func Scrub(s string) string {
	s = secretRe.ReplaceAllString(s, "[REDACTED]")
	for _, rule := range secrets {
		s = mask(rule, s)
	}
	return s
}

var homes = regexp.MustCompile(`(^|[^\w.~-])(?:/Users|/home)/([^/\s"'<>:;,()\[\]]+)`)

// ScrubReport makes what a program said when it failed fit to be shown. It says
// "~" for the home directory, on whatever device that is.
func ScrubReport(s string) string {
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		s = strings.ReplaceAll(s, home+"/", "~/")
	}
	return Scrub(homes.ReplaceAllStringFunc(s, func(found string) string {
		at := homes.FindStringSubmatch(found)
		if at[2] == "Shared" {
			return found
		}
		return at[1] + "~"
	}))
}

// mask keeps what the rule captured and takes out the rest of what it matched.
func mask(rule *regexp.Regexp, s string) string {
	var out strings.Builder
	done := 0
	for _, at := range rule.FindAllStringSubmatchIndex(s, -1) {
		out.WriteString(s[done:at[0]])
		done = at[0]
		for i := 2; i < len(at); i += 2 {
			if at[i] < 0 {
				continue
			}
			if at[i] > done {
				out.WriteString("[REDACTED]")
			}
			out.WriteString(s[at[i]:at[i+1]])
			done = at[i+1]
		}
		if at[1] > done {
			out.WriteString("[REDACTED]")
		}
		done = at[1]
	}
	return out.String() + s[done:]
}
