package cli

import (
	"regexp"
	"slices"
	"strings"

	"github.com/appversal/appstorys-cli/internal/extract"
)

// This file finds the app and account ids that init calls of older SDKs pass
// where today's pass one API key.

// idLabel reports whether an argument's label is an app or account id's, in any
// spelling: accountId, accountID, account_id, ACCOUNT_ID.
func idLabel(label string) (app, account bool) {
	l := strings.ToLower(strings.ReplaceAll(label, "_", ""))
	return l == "appid", l == "accountid"
}

// argSource is a's source text.
func argSource(a extract.Arg, src []byte) string {
	if a.Text == "" && a.Node != nil {
		return a.Node.Utf8Text(src)
	}
	return a.Text
}

var (
	ktNotID    = regexp.MustCompile(`(?i)key|token|user|customer`) // labels
	ktTail     = regexp.MustCompile(`(?:!!|\.(?:trim\w*|toString|orEmpty|lowercase|uppercase|toLowerCase|toUpperCase|ifEmpty|ifBlank)\s*(?:\(\)|\{[^{}]*\})|\s+as\s+\w+\??|\s*\?:[^()]*)$`)
	ktTemplate = regexp.MustCompile(`^"\$(?:\{([^{}]+)\}|(\w+))"$`)
	ktLiteral  = regexp.MustCompile(`^"([^"$]*)"$`)
	ktName     = regexp.MustCompile(`^(?:\w+(?:@\w+)?(?:\(\))?(?:\?|!!)?\.)*(\w+)(?:@\w+)?(?:\(\))?$`)
	ktIndex    = regexp.MustCompile(`^([\w.]+)\[(.+)\]$`)
	ktRead     = regexp.MustCompile(`^((?:[\w?!()]+\.)*(?:get|read|require|load|string|decode|decrypt)\w*)(?:<[\w?, ]+>)?\((.+)\)$`)
	ktGiven    = regexp.MustCompile(`\bR\.string\.(\w+)|^\s*"([^"$]+)"|^\s*(?:\w+\.)*([A-Z][A-Z0-9_]+)\s*(?:,|$)`)
	ktElse     = regexp.MustCompile(`^if\s*\(`)
	ktContext  = regexp.MustCompile(`^this$|(?i)(?:context|ctx|application|activity|scope|owner|lifecycle|user|user_?id)$|^(?:app|instance|current)$`)
)

// ktValueName is the name the Kotlin expression text reads its value by, which
// may be a resource's or a setting's: `BuildConfig.APP_ID`, `getString(R.string.app_id)`.
// It is "" for one that only uses names to get at something else: `keyFor(appId)`.
func ktValueName(text string) string {
	text = strings.TrimSpace(text)
	for {
		at := ktTail.FindStringIndex(text)
		if at == nil {
			break
		}
		text = text[:at[0]]
	}
	if a, b, ok := ktBranches(text); ok {
		// Both have to be the same id.
		n, m := ktValueName(a), ktValueName(b)
		if appIDRe.MatchString(n) && appIDRe.MatchString(m) || accountIDRe.MatchString(n) && accountIDRe.MatchString(m) {
			return n
		}
		return ""
	}
	if m := ktTemplate.FindStringSubmatch(text); m != nil {
		return ktValueName(m[1] + m[2])
	}
	if m := ktLiteral.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	if m := ktName.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	m := ktIndex.FindStringSubmatch(text)
	if m == nil {
		m = ktRead.FindStringSubmatch(text)
	}
	if m == nil || keyWord.MatchString(m[1]) {
		return ""
	}
	if given := ktGiven.FindStringSubmatch(m[2]); given != nil {
		return given[1] + given[2] + given[3]
	}
	return ""
}

// ktBranches are the values of `if (...) a else b`.
func ktBranches(text string) (a, b string, ok bool) {
	head := ktElse.FindString(text)
	if head == "" {
		return "", "", false
	}
	end := (&textReader{src: text, ext: ".kt"}).code(len(head))
	a, b, ok = strings.Cut(text[min(end+1, len(text)):], "else")
	inner := func(s string) string {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
			s = s[1 : len(s)-1]
		}
		return s
	}
	return inner(a), inner(b), ok
}

// androidIDs are the arguments of an Android init call that are an older SDK's
// app and account ids, or none. A label settles it. The names of the values do
// only for both ids, side by side and where the key would be, since today's call
// can have such a value beside its key: `initialize(this, KEY, session.accountId)`.
func androidIDs(args []extract.Arg, src []byte) (ids []extract.Arg, labelled bool) {
	app, account := -1, -1
	for i, a := range args {
		if a.Name == "token" {
			return nil, false
		}
		isApp, isAccount := idLabel(a.Name)
		if isApp {
			app, labelled = i, true
		}
		if isAccount {
			account, labelled = i, true
		}
	}
	for i, a := range args {
		name := ktValueName(argSource(a, src))
		if isApp, isAccount := idLabel(a.Name); isApp || isAccount {
			continue
		} else if !labelled && keyWord.MatchString(a.Name+" "+name) {
			return nil, false // it has its key
		} else if ktNotID.MatchString(a.Name) {
			continue
		}
		if app < 0 && appIDRe.MatchString(name) {
			app = i
		} else if account < 0 && accountIDRe.MatchString(name) {
			account = i
		}
	}
	at := []int{app, account}
	slices.Sort(at)
	if !labelled {
		if at[0] < 0 {
			return nil, false
		}
		if args[at[0]].Name == "" && args[at[1]].Name == "" {
			if at[1] != at[0]+1 {
				return nil, false
			}
			for _, a := range args[:at[0]] { // the key may be there
				if text := strings.TrimSpace(argSource(a, src)); a.Name == "" && (ktLiteral.MatchString(text) || !ktContext.MatchString(ktValueName(text))) {
					return nil, false
				}
			}
		}
	}
	for _, i := range at {
		if i >= 0 {
			ids = append(ids, args[i])
		}
	}
	return ids, labelled
}
