package boundary

import "regexp"

var (
	keyBegins = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY`)
	keyEnds   = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY`)
	keyBody   = regexp.MustCompile(`[A-Za-z0-9+/=]{16,}`)
	accessKey = regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA)[A-Z2-7]{16}\b`)
)

// keyLines is how far the end of a private key is looked for.
const keyLines = 200

// HideSecrets gives lines from to to of a file (the first is 1) without the
// secrets in them. A recognised token is replaced; a line that may hold a
// secret in another way is not given at all. What is outside the range
// counts: a key that begins above it, a token that goes on below it, a label
// above it. name is the file's: a document is read as text for people.
func HideSecrets(name string, file []string, from, to int) (out []string, redactions, withheld int) {
	hide := map[int]string{} // by index
	for i := max(0, from-1-keyLines); i < to; i++ {
		if accessKey.MatchString(file[i]) { // its secret is beside it
			for j := max(0, i-2); j <= min(len(file)-1, i+2); j++ {
				hide[j] = "beside an access key"
			}
		}
		if !keyBegins.MatchString(file[i]) {
			continue
		}
		end := i
		for j := i; j < min(len(file), i+keyLines); j++ {
			if keyEnds.MatchString(file[j]) {
				end = j
				break
			}
		}
		if end == i { // cut off, or only named
			for end+1 < len(file) && keyBody.MatchString(file[end+1]) {
				end++
			}
		}
		for ; i <= end; i++ {
			hide[i] = "private key"
		}
		i--
	}
	for i := to; i < min(len(file), to+2); i++ {
		if accessKey.MatchString(file[i]) {
			for j := max(0, i-2); j < to; j++ {
				hide[j] = "beside an access key"
			}
		}
	}
	for i := max(0, from-2); i < to && i+1 < len(file); i++ {
		if brokenToken(file[i] + "\n" + file[i+1]) {
			hide[i], hide[i+1] = "token over two lines", "token over two lines"
		}
	}
	belowLabels(name, file, from, to, hide)
	check := RedactDocument
	if IsCode(name) {
		check = func(line string) (string, int, string) { return redact(line, secretInCode) }
	}
	for i := from - 1; i < to; i++ {
		clean, n, why := check(file[i])
		if hide[i] != "" {
			why = hide[i]
		}
		if why != "" {
			clean, n = "[line withheld, it may hold a secret: "+why+"]", 0
			withheld++
		}
		redactions += n
		out = append(out, clean)
	}
	return out, redactions, withheld
}
