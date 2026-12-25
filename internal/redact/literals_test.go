package redact

import (
	"math/rand"
	"regexp/syntax"
	"slices"
	"strings"
	"testing"
	"unicode"
)

// redactEveryRule is Redact without the literal check: every regex runs.
func redactEveryRule(s string) string {
	for _, r := range rules() {
		s = applyRule(s, r)
	}
	return s
}

// generate returns a random string that re matches, ignoring anchors and
// word boundaries. Case-insensitive letters come out in a random case,
// including the two non-ASCII runes that fold to "s" and "k".
func generate(rng *rand.Rand, re *syntax.Regexp) string {
	var b strings.Builder
	switch re.Op {
	case syntax.OpLiteral:
		for _, r := range re.Rune {
			if re.Flags&syntax.FoldCase != 0 {
				for range rng.Intn(4) {
					r = unicode.SimpleFold(r)
				}
			}
			b.WriteRune(r)
		}
	case syntax.OpCharClass:
		i := rng.Intn(len(re.Rune)/2) * 2
		b.WriteRune(re.Rune[i] + rune(rng.Intn(int(min(re.Rune[i+1]-re.Rune[i], 100))+1)))
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		b.WriteByte('x')
	case syntax.OpCapture, syntax.OpConcat:
		for _, sub := range re.Sub {
			b.WriteString(generate(rng, sub))
		}
	case syntax.OpAlternate:
		b.WriteString(generate(rng, re.Sub[rng.Intn(len(re.Sub))]))
	case syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpRepeat:
		lo, hi := re.Min, re.Max
		switch re.Op {
		case syntax.OpStar:
			lo, hi = 0, 3
		case syntax.OpPlus:
			lo, hi = 1, 4
		case syntax.OpQuest:
			lo, hi = 0, 1
		}
		if hi < 0 {
			hi = lo + 3
		}
		for range lo + rng.Intn(hi-lo+1) {
			b.WriteString(generate(rng, re.Sub[0]))
		}
	}
	return b.String()
}

// TestLiteralCheckNeverSkipsAMatch generates texts each rule matches and
// checks that the rule's literals are in them, and that Redact gives the
// same result as running every regex.
func TestLiteralCheckNeverSkipsAMatch(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for i, p := range slices.Concat(gitleaksRules, extraRules) {
		r := rules()[i]
		if r.id != p.id {
			t.Fatalf("rule %d is %s, want %s: a rule was dropped", i, r.id, p.id)
		}
		parsed, err := syntax.Parse(p.raw, syntax.Perl)
		if err != nil {
			t.Fatalf("%s: %v", p.id, err)
		}
		matched := 0
		for n := range 20 {
			text := "see " + generate(rng, parsed) + " ok"
			if n == 0 && p.id == "kubernetes-secret-yaml" {
				// Random text almost never meets this rule's word boundaries.
				text = "Kind: SECRET\nmetadata:\n  name: x\ndata:\n  password: aHVudGVyMmh1bnRlcjI=\n"
			}
			if !r.re().MatchString(text) {
				continue // the anchors the generator ignores didn't hold
			}
			matched++
			if !r.mayMatch(foldASCII(text)) {
				t.Errorf("%s matches %q, which has none of %q", p.id, text, r.literals)
			}
			if !HasSecret(text) {
				t.Errorf("%s: HasSecret(%q) = false", p.id, text)
			}
			if matched == 1 {
				if got, want := Redact(text), redactEveryRule(text); got != want {
					t.Errorf("%s: Redact(%q) = %q, want %q", p.id, text, got, want)
				}
			}
		}
		if matched == 0 {
			t.Errorf("%s: no generated text matched, so nothing was checked", p.id)
		}
	}
}

// A rule with no literals runs its regex on every message, and enough of
// those make indexing slow again.
func TestEveryRuleHasLiterals(t *testing.T) {
	for _, r := range rules() {
		if len(r.literals) == 0 {
			t.Errorf("%s has no required literal", r.id)
		}
	}
}

func TestRequiredLiterals(t *testing.T) {
	for _, tc := range []struct {
		re   string
		want []string
	}{
		{`ghp_[0-9a-zA-Z]{36}`, []string{"ghp_"}},
		{`(?i)[\w.-]{0,50}?(?:linear)[ =]{1,9}x`, []string{"linear"}},
		{`(?:sk|rk)_(?:test|live)_[a-z]+`, []string{"sk_test_", "sk_live_", "rk_test_", "rk_live_"}},
		{`(?:abc|[a-z]+)`, nil},
		{`(?:abc)?[a-z]+`, nil},
		{`(?:abc)*x`, []string{"x"}},
		{`(?:abc){0,2}[a-z]`, nil},
		{`[a-z]{3}[|%][0-9]`, []string{"%", "|"}},
		{`x[aé]yz`, []string{"yz"}},
	} {
		parsed, err := syntax.Parse(tc.re, syntax.Perl)
		if err != nil {
			t.Fatal(err)
		}
		got := requiredLiterals(parsed)
		slices.Sort(got)
		slices.Sort(tc.want)
		if !slices.Equal(got, tc.want) {
			t.Errorf("requiredLiterals(%s) = %q, want %q", tc.re, got, tc.want)
		}
	}
}

func BenchmarkRedact(b *testing.B) {
	s := strings.Repeat("Ran go test ./... in internal/store and fixed the index lock. ", 11)
	b.SetBytes(int64(len(s)))
	for b.Loop() {
		Redact(s)
	}
}
