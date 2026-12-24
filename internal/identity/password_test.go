package identity

import "testing"

func TestPasswordPolicy(t *testing.T) {
	const email = "dewi.lestari@example.test"
	cases := map[string][]string{
		"PASSWORD_TOO_SHORT": {"short1!"},
		"PASSWORD_TOO_COMMON": {
			"aaaaaaaa", "abcabcabc", "12341234", // one unit repeated
			"12345678", "87654321", "abcdefgh", "QWERTYUIOP", "asdfghjk", // straight runs
			"Password123!", "P@ssw0rd", "2024welcome", "lobbypadel99", // well-known words
			"Dewi.Lestari@example.test", "dewi.lestari2026", // the email
		},
		"": {"kopi-susu-pagi", "Rally7#Net-blue", "padel court at dawn", "83920175", "ééééééé1"},
	}
	for want, passwords := range cases {
		for _, pw := range passwords {
			if got := passwordProblem(pw, email); got != want {
				t.Errorf("%q = %q, want %q", pw, got, want)
			}
		}
	}
	long := make([]byte, 129)
	for i := range long {
		long[i] = byte('a' + i*7%23)
	}
	if got := passwordProblem(string(long), email); got != "PASSWORD_TOO_LONG" {
		t.Errorf("129 characters = %q", got)
	}
}
