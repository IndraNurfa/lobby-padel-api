package identity

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	minPassword = 8
	maxPassword = 128
)

// commonWords are refused when only digits or symbols surround them (D-051).
var commonWords = []string{"password", "passwd", "qwerty", "admin", "administrator", "welcome",
	"letmein", "iloveyou", "monkey", "dragon", "sunshine", "princess", "football", "baseball",
	"superman", "secret", "login", "padel", "lobby", "lobbypadel"}

// runs are sequences people type in a straight line, checked both ways.
var runs = []string{"abcdefghijklmnopqrstuvwxyz", "012345678901234567890", "qwertyuiopasdfghjklzxcvbnm"}

var lookAlikes = strings.NewReplacer("@", "a", "0", "o", "$", "s", "1", "i", "3", "e")

// passwordProblem returns the error code of a weak password, or "".
func passwordProblem(password, email string) string {
	switch n := utf8.RuneCountInString(password); {
	case n < minPassword:
		return "PASSWORD_TOO_SHORT"
	case n > maxPassword:
		return "PASSWORD_TOO_LONG"
	}
	p := strings.ToLower(password)
	if repeated(p) || straight(p) || commonWord(p) || fromEmail(p, strings.ToLower(email)) {
		return "PASSWORD_TOO_COMMON"
	}
	return ""
}

func notLetter(r rune) bool { return !unicode.IsLetter(r) }

// repeated reports one unit of up to four characters over and over.
func repeated(p string) bool {
	r := []rune(p)
	for unit := 1; unit <= 4; unit++ {
		same := true
		for i := unit; i < len(r) && same; i++ {
			same = r[i] == r[i-unit]
		}
		if same {
			return true
		}
	}
	return false
}

func straight(p string) bool {
	back := []rune(p)
	slices.Reverse(back)
	return slices.ContainsFunc(runs, func(run string) bool {
		return strings.Contains(run, p) || strings.Contains(run, string(back))
	})
}

func commonWord(p string) bool {
	core := strings.TrimFunc(p, notLetter)
	return slices.Contains(commonWords, core) || slices.Contains(commonWords, lookAlikes.Replace(core))
}

func fromEmail(p, email string) bool {
	local, _, _ := strings.Cut(email, "@")
	if p == email {
		return true
	}
	return utf8.RuneCountInString(local) >= 4 && strings.TrimFunc(p, notLetter) == strings.TrimFunc(local, notLetter)
}
