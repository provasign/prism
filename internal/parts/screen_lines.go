package parts

import "bytes"

// Every rule about names, calls and headers needs one of these words, in
// any case. Keep the list in step with the rules: TestScreeningWindows
// compares the result with matching the rules against whole files.
var screenedWords = [][]byte{
	[]byte("pass"), []byte("pw"), []byte("secret"), []byte("token"), []byte("key"), []byte("auth"),
	[]byte("credential"), []byte("connectionstring"), []byte("getconnection"), []byte("mysqli"),
	[]byte("mysql_connect"), []byte("pg_connect"), []byte("pdo"), []byte("login"), []byte("signin"),
	[]byte("ssn"), []byte("social"), []byte("credit"), []byte("card"), []byte("birth"),
	[]byte("bearer"), []byte("basic"), []byte("://"), []byte("kind"), []byte("-----begin"),
}

// Every alternative of knownToken contains one of these, in this case.
var tokenMarks = [][]byte{
	[]byte("AKIA"), []byte("ASIA"), []byte("ghp_"), []byte("gho_"), []byte("ghu_"), []byte("ghs_"), []byte("ghr_"),
	[]byte("github_pat_"), []byte("glpat-"), []byte("xox"), []byte("sk-"), []byte("k_live_"), []byte("k_test_"),
	[]byte("AIza"), []byte("eyJ"), []byte("npm_"), []byte("hooks.slack.com"), []byte("/api/webhooks/"), []byte("SG."),
	[]byte("AccountKey="), []byte("SharedAccessKey="), []byte("hvs."), []byte("hvb."), []byte("hf_"), []byte("GOCSPX-"),
	[]byte("ya29."), []byte("dop_v1_"), []byte("shpat_"), []byte("shpca_"), []byte("shppa_"), []byte("shpss_"),
	[]byte("pypi-AgE"), []byte("dapi"), []byte("whsec_"), []byte("ATATT3"), []byte(":AA"), []byte("AGE-SECRET-KEY-1"),
}

// A rule can start before its word, as a call split over lines does, and a
// value may follow on a later line.
const linesBefore, linesAfter = 2, 5

// screenedText returns the parts of data that a screening rule could match,
// in whole lines. Most text has none, and matching every rule against all of
// it costs more than parsing it.
func screenedText(data []byte) (near, tokens, digits [][]byte) {
	lower := make([]byte, len(data))
	for i, c := range data {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		lower[i] = c
	}
	return linesAround(data, lower, screenedWords, linesBefore, linesAfter), linesAround(data, data, tokenMarks, 0, 0), digitLines(data)
}

func linesAround(data, search []byte, words [][]byte, before, after int) [][]byte {
	next := make([]int, len(words)) // the next place of each word
	for i, word := range words {
		next[i] = bytes.Index(search, word)
	}
	var out [][]byte
	start, end := 0, -1
	for {
		at := -1
		for i, place := range next {
			if place >= 0 && place < end {
				// Still inside the lines already taken.
				if place = bytes.Index(search[end:], words[i]); place >= 0 {
					place += end
				}
				next[i] = place
			}
			if place >= 0 && (at < 0 || place < at) {
				at = place
			}
		}
		// Lines that already belong to a block can start another word's.
		if at < 0 {
			break
		}
		from := lineStart(data, at, before)
		if end >= 0 && from > end {
			out = append(out, data[start:end])
			start = from
		} else if end < 0 {
			start = from
		}
		end = lastLine(data, at, search, words, after)
	}
	if end >= 0 {
		out = append(out, data[start:end])
	}
	return out
}

func lineStart(data []byte, at, before int) int {
	for ; ; before-- {
		at = bytes.LastIndexByte(data[:at], '\n')
		if at < 0 {
			return 0
		}
		if before == 0 {
			return at + 1
		}
	}
}

// lastLine ends the block that the word at place at opens. Every further
// word inside it moves the end on.
func lastLine(data []byte, at int, search []byte, words [][]byte, after int) int {
	end, left := at, after
	for {
		i := bytes.IndexByte(data[end:], '\n')
		if i < 0 {
			return len(data)
		}
		line := search[end : end+i]
		for _, word := range words {
			if bytes.Contains(line, word) {
				left = after
				break
			}
		}
		end += i + 1
		if left == 0 {
			return end
		}
		left--
	}
}

// digitLines returns the lines with nine or more digits in a row, blanks and
// dashes between them aside: card numbers and social security numbers.
func digitLines(data []byte) [][]byte {
	var out [][]byte
	run := 0
	for i := 0; i < len(data); i++ {
		switch c := data[i]; {
		case c >= '0' && c <= '9':
			run++
		case c != ' ' && c != '-':
			run = 0
		}
		if run < 9 {
			continue
		}
		start, end := lineStart(data, i, 0), len(data)
		if n := bytes.IndexByte(data[i:], '\n'); n >= 0 {
			end = i + n + 1
		}
		out = append(out, data[start:end])
		run, i = 0, end-1
	}
	return out
}
