package store

import "testing"

func TestNormalizeMatch(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", `""`},
		{"   ", `""`},
		{"auth", `auth*`},
		{"auth login", `auth* login*`},
		{`"exact phrase"`, `"exact phrase"`},
		{`auth "exact phrase" token`, `auth* "exact phrase" token*`},
		// FTS operator characters in bare words must not leak into the MATCH
		// expression: sanitizeToken strips them from around a word.
		{`(AND) NEAR (foo)`, `"AND"* "NEAR"* foo*`},
		// Uppercase AND/OR/NOT between terms are boolean operators.
		{`download OR extract OR app`, `download* OR extract* OR app*`},
		{`auth AND token NOT oauth`, `auth* AND token* NOT oauth*`},
		{`auth OR "exact phrase"`, `auth* OR "exact phrase"`},
		// Operators without a term on each side are dropped.
		{`OR auth`, `auth*`},
		{`auth OR`, `auth*`},
		{`auth OR AND token`, `auth* AND token*`},
		{`NOT`, `""`},
		{`auth OR !!!`, `auth*`},
		{`auth NOT !!! token`, `auth* NOT token*`},
		{`NOT auth`, `""`},
		{`NOT auth token`, `token*`},
		// Lowercase operator words are ordinary search terms.
		{`this or that`, `this* or* that*`},
		// A word with punctuation inside is a phrase, because the index
		// splits it at the punctuation too, or the word without it.
		{`semi:colon`, `("semi:colon"* OR "semicolon"*)`},
		{`(store/store.go),`, `("store/store.go"* OR "storestorego"*)`},
		{`a.b`, `"a.b"*`},
		{`A.N.D`, `("A.N.D"* OR "AND"*)`},
		// The index sees no word in a dash or an arrow, so it is dropped.
		{`auth — login →`, `auth* login*`},
		{`auth NOT —`, `auth*`},
		{`auth OR → login`, `auth* OR login*`},
		{`auth — 404`, `auth* 404*`},
		{`🤖`, `🤖*`},
		{`isn't fixed.`, `(("isn't"* OR "isnt"*) AND fixed*)`},
		{`auth NOT sub-agent log OR x`, `auth* NOT (("sub-agent"* OR "subagent"*) AND log*) OR x*`},
		{`snake_case`, `snake_case*`},
		{`"un"closed`, `"un" closed*`},
		// Unicode letters survive (anything > 127 is preserved).
		{`café`, `café*`},
		// Quoted phrases pass punctuation through (sanitizePhrase only strips quotes).
		{`"!!!"`, `"!!!"`},
	}
	for _, c := range cases {
		if got := normalizeMatch(c.in); got != c.want {
			t.Errorf("normalizeMatch(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestNormalizeMatchTrigram(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", ""},
		{"   ", ""},
		// <3 char tokens get dropped entirely.
		{"a", ""},
		{"ab", ""},
		{"to be", ""},
		{"auth", `"auth"`},
		{"webhookRetry snake_case", `"webhookRetry" "snake_case"`},
		{`"exact phrase"`, `"exact phrase"`},
		// Phrase shorter than 3 chars also dropped.
		{`"hi"`, ""},
		// Mixed short+long: short dropped, long kept.
		{`a longerword`, `"longerword"`},
		// FTS operators sanitized like bare words.
		{`(AND)`, `"AND"`},
		// Operators pass through. If a short term is dropped from a query
		// with operators, the trigram branch is skipped entirely.
		{`download OR app`, `"download" OR "app"`},
		{`download NOT scratch`, `"download" NOT "scratch"`},
		{`ab OR download`, ""},
		{`download NOT ab`, ""},
		{`download AND ab OR zzzz`, ""},
		{`a OR NOT download`, ""},
		// A leading NOT excludes; it never turns into a search for its term.
		{`NOT download`, ""},
		{`NOT download extract`, ""},
	}
	for _, c := range cases {
		if got := normalizeMatchTrigram(c.in); got != c.want {
			t.Errorf("normalizeMatchTrigram(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSanitizeToken(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"abc", "abc"},
		{"abc123", "abc123"},
		{"snake_case", "snake_case"},
		{"camelCase", "camelCase"},
		{"has-dash", "has-dash"},
		{"a.b.c.", "a.b.c"},
		{"--since", "since"},
		{`a"b`, "a b"},
		{"(foo)", "foo"},
		{"café", "café"},
		{"", ""},
	}
	for _, c := range cases {
		if got := sanitizeToken(c.in); got != c.want {
			t.Errorf("sanitizeToken(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSanitizePhrase(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{`hello world`, `hello world`},
		{`has "quotes" inside`, `has quotes inside`},
		{`  trimmed  `, `trimmed`},
		{`""`, ``},
	}
	for _, c := range cases {
		if got := sanitizePhrase(c.in); got != c.want {
			t.Errorf("sanitizePhrase(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// The index splits text at punctuation, so a query word has to be split
// the same way or it can never match.
func TestSearch_WordsWithPunctuation(t *testing.T) {
	db := openTestDB(t)
	want := seed(t, db, &Session{Agent: "codex", UID: "sess-a", StartedAt: 100, SourcePath: "/tmp/a.jsonl"},
		[]Message{{Ordinal: 0, Role: "user", TS: 100, Content: "The codello-plugin hook in internal/store/search.go isn't fixed, see COD-3562."}})
	seed(t, db, &Session{Agent: "codex", UID: "sess-b", StartedAt: 100, SourcePath: "/tmp/b.jsonl"},
		[]Message{{Ordinal: 0, Role: "user", TS: 100, Content: "A plugin store and a search, 3562 of them, fixed by codello."}})
	for _, q := range []string{
		"codello-plugin", "codello-plug", "search.go", "store/search.go", "COD-3562", "cod-3562 hook",
		"isn't", "(codello-plugin)", "hook:", `"codello-plugin" fixed`,
	} {
		results, err := db.Search(Query{Text: q})
		if err != nil {
			t.Fatalf("Search(%q): %v", q, err)
		}
		if len(results) != 1 || results[0].SessionID != want {
			t.Errorf("Search(%q) returned %d sessions, want only sess-a", q, len(results))
		}
	}
}

// People write one word several ways, and sentences are full of
// possessives, so the word without its punctuation has to match too.
func TestSearch_PunctuatedWordMatchesOtherSpellings(t *testing.T) {
	db := openTestDB(t)
	want := seed(t, db, &Session{Agent: "codex", UID: "sess-a", StartedAt: 100, SourcePath: "/tmp/a.jsonl"},
		[]Message{{Ordinal: 0, Role: "user", TS: 100, Content: "What is the webhook retry policy for each user? The subagent runs on nodejs."}})
	for _, q := range []string{
		"what's webhook retry", "user's webhook", "user(s)", "sub-agent", "Node.js", `retry"policy`,
		"retry NOT stripe's", "user's webhook — retry", "A.N.D OR webhook", "stripe OR sub-agent webhook",
	} {
		results, err := db.Search(Query{Text: q})
		if err != nil {
			t.Fatalf("Search(%q): %v", q, err)
		}
		if len(results) != 1 || results[0].SessionID != want {
			t.Errorf("Search(%q) returned %d sessions, want sess-a", q, len(results))
		}
	}
	results, err := db.Search(Query{Text: "webhook NOT sub-agent — retry"})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Errorf("NOT kept a session that has both excluded words")
	}
}
