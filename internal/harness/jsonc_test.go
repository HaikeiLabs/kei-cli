package harness

import "testing"

func TestJSONCToJSON(t *testing.T) {
	cases := []struct {
		name, in, want string
		comments       bool
	}{
		{"plain JSON is unchanged", "{\n  \"a\": [1, 2],\n\n  \"b\": {}\n}\n", "{\n  \"a\": [1, 2],\n\n  \"b\": {}\n}\n", false},
		{"whole-line comment", "{\n  // c\n  \"a\": 1\n}", "{\n  \"a\": 1\n}", true},
		{"end-of-line comment", "{\n  \"a\": 1 // c\n}", "{\n  \"a\": 1\n}", true},
		{"block comment over lines", "{\n  /* x\n  y */\n  \"a\": 1\n}", "{\n  \"a\": 1\n}", true},
		{"comment marks in strings", `{"a": "http://x/*y*/", "b": "q\"//,]"}`, `{"a": "http://x/*y*/", "b": "q\"//,]"}`, false},
		{"trailing commas", `{"a": [1, 2, ], "b": ",}",}`, `{"a": [1, 2 ], "b": ",}"}`, false},
		{"trailing comma before a comment", "{\"a\": 1, // c\n}", "{\"a\": 1\n}", true},
		{"comment without a final newline", "{}\n// c", "{}\n", true},
		{"unterminated block stays invalid", "{} /* c", "{} /* c", false},
		{"unterminated string", `{"a`, `{"a`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, comments := jsoncToJSON([]byte(tc.in))
			if string(got) != tc.want || comments != tc.comments {
				t.Errorf("got %q, %v; want %q, %v", got, comments, tc.want, tc.comments)
			}
		})
	}
}
