package redact

import (
	"regexp/syntax"
	"strings"
)

// Most rules can only match text that contains a fixed string, such as
// "ghp_" or "linear". Looking for that string is hundreds of times
// cheaper than running the regex, so Redact does it first and runs only
// the rules whose string is present. The strings come from the regex
// itself rather than from a hand-kept list, so skipping a rule can never
// skip a match.

// maxLiterals caps how many alternatives one rule may expand to. A rule
// that needs more is treated as having no fixed string at that point.
const maxLiterals = 16

// requiredLiterals returns strings, folded by foldASCII, at least one of
// which occurs in the folded form of every text re matches. It returns
// nil when it can't find such a set; the rule then has to run every time.
func requiredLiterals(re *syntax.Regexp) []string {
	if lits, ok := exactLiterals(re); ok {
		if minLen(lits) == 0 {
			return nil
		}
		return lits
	}
	switch re.Op {
	case syntax.OpCapture, syntax.OpPlus:
		return requiredLiterals(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min >= 1 {
			return requiredLiterals(re.Sub[0])
		}
	case syntax.OpAlternate:
		var all []string
		for _, sub := range re.Sub {
			lits := requiredLiterals(sub)
			if lits == nil {
				return nil
			}
			all = append(all, lits...)
		}
		return all
	case syntax.OpConcat:
		// Every part has to match, so any one part's strings will do.
		// Join neighbors that are fixed strings and keep the longest,
		// or on a tie the part with the fewest alternatives.
		var best []string
		consider := func(lits []string) {
			n, m := minLen(lits), minLen(best)
			if n > m || n > 0 && n == m && len(lits) < len(best) {
				best = lits
			}
		}
		run := []string{""}
		for _, sub := range re.Sub {
			lits, ok := exactLiterals(sub)
			if !ok {
				consider(run)
				run = []string{""}
				consider(requiredLiterals(sub))
				continue
			}
			joined, ok := cross(run, lits)
			if !ok {
				consider(run)
				joined = lits
			}
			run = joined
		}
		consider(run)
		return best
	}
	return nil
}

// exactLiterals returns every string re can match, folded by foldASCII,
// if there are at most maxLiterals of them and all are ASCII.
func exactLiterals(re *syntax.Regexp) ([]string, bool) {
	switch re.Op {
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText,
		syntax.OpEndText, syntax.OpWordBoundary, syntax.OpNoWordBoundary:
		return []string{""}, true
	case syntax.OpLiteral:
		s := foldASCII(string(re.Rune))
		return []string{s}, isASCII(s)
	case syntax.OpCharClass:
		var lits []string
		for i := 0; i < len(re.Rune); i += 2 {
			if re.Rune[i+1]-re.Rune[i] >= maxLiterals {
				return nil, false
			}
			for r := re.Rune[i]; r <= re.Rune[i+1]; r++ {
				s := foldASCII(string(r))
				if !isASCII(s) {
					return nil, false
				}
				lits = append(lits, s)
			}
		}
		return union(nil, lits)
	case syntax.OpCapture:
		return exactLiterals(re.Sub[0])
	case syntax.OpQuest:
		lits, ok := exactLiterals(re.Sub[0])
		if !ok {
			return nil, false
		}
		return union([]string{""}, lits)
	case syntax.OpConcat:
		all := []string{""}
		for _, sub := range re.Sub {
			lits, ok := exactLiterals(sub)
			if !ok {
				return nil, false
			}
			if all, ok = cross(all, lits); !ok {
				return nil, false
			}
		}
		return all, true
	case syntax.OpAlternate:
		var all []string
		for _, sub := range re.Sub {
			lits, ok := exactLiterals(sub)
			if !ok {
				return nil, false
			}
			if all, ok = union(all, lits); !ok {
				return nil, false
			}
		}
		return all, true
	}
	return nil, false
}

// cross returns every a followed by every b, or false past maxLiterals.
func cross(a, b []string) ([]string, bool) {
	if len(a)*len(b) > maxLiterals {
		return nil, false
	}
	out := make([]string, 0, len(a)*len(b))
	for _, x := range a {
		for _, y := range b {
			out = append(out, x+y)
		}
	}
	return out, true
}

// union returns the distinct strings of a and b, or false when there are
// none or more than maxLiterals.
func union(a, b []string) ([]string, bool) {
	seen := map[string]bool{}
	var out []string
	for _, list := range [][]string{a, b} {
		for _, s := range list {
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out, len(out) > 0 && len(out) <= maxLiterals
}

// minLen is the length of the shortest string, or 0 for an empty list.
func minLen(lits []string) int {
	if len(lits) == 0 {
		return 0
	}
	n := len(lits[0])
	for _, s := range lits[1:] {
		n = min(n, len(s))
	}
	return n
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// foldASCII lowercases ASCII letters and maps the two non-ASCII runes
// that a case-insensitive regex treats as ASCII letters: U+017F (long s)
// matches "s" and U+212A (Kelvin sign) matches "k". Other bytes are
// unchanged.
func foldASCII(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'A' <= c && c <= 'Z':
			c += 'a' - 'A'
		case c == 0xC5 && strings.HasPrefix(s[i:], "\u017f"):
			c = 's'
			i++
		case c == 0xE2 && strings.HasPrefix(s[i:], "\u212a"):
			c = 'k'
			i += 2
		}
		b.WriteByte(c)
	}
	return b.String()
}
