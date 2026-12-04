package logsvl

import "testing"

// The cases mirror what the console actually sends: buildQuery's chip rows
// ((chips) AND free-text with explicit operators), typed prefixes and the
// traceback presets. Wire behavior must not change across the storage
// switch, so these are the contract.
func TestTranslateQuery(t *testing.T) {
	cases := []struct{ fts, want string }{
		{``, `*`},
		{`   `, `*`},
		{`error`, `"error"`},
		{`"out of memory"`, `"out of memory"`},
		{`Traceback OR ERROR OR WARNING`, `"Traceback" OR "ERROR" OR "WARNING"`},
		{`(timeout) AND ("out of memory" OR "no such container")`,
			`( "timeout" ) AND ( "out of memory" OR "no such container" )`},
		{`ERR*`, `"ERR"*`},
		{`error NOT timeout`, `"error" NOT "timeout"`},
		{`line:error`, `"error"`},                    // column filter degrades
		{`msg:"OOM killer"`, `"OOM killer"`},         // quoted value after column
		{`"He said ""stop"""`, `"He said ""stop"""`}, // doubled quotes survive
	}
	for _, c := range cases {
		got, err := translateQuery(c.fts)
		if err != nil {
			t.Fatalf("translateQuery(%q): %v", c.fts, err)
		}
		if got != c.want {
			t.Errorf("translateQuery(%q)\n got %s\nwant %s", c.fts, got, c.want)
		}
	}
}

func TestTranslateQueryUnterminated(t *testing.T) {
	if _, err := translateQuery(`"unterminated`); err == nil {
		t.Fatal("want error for unterminated phrase")
	}
}

func TestParseEndpoint(t *testing.T) {
	if _, err := parseEndpoint(""); err == nil {
		t.Fatal("empty endpoint must fail")
	}
	if _, err := parseEndpoint("ftp://x"); err == nil {
		t.Fatal("non-http scheme must fail")
	}
	if got, err := parseEndpoint("http://vlogs:9428/"); err != nil || got != "http://vlogs:9428" {
		t.Fatalf("trailing slash not trimmed: %q %v", got, err)
	}
}
