package merge

import (
	"bytes"
	"unicode/utf8"
)

const (
	MaxBytes = 4 << 20
	maxCells = 25_000_000
)

func IsText(b []byte) bool {
	head := b
	if len(head) > 8000 {
		head = head[:8000]
	}
	return !bytes.Contains(head, []byte{0}) && utf8.Valid(b)
}

func splitLines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	var out []string
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			out = append(out, string(b))
			break
		}
		out = append(out, string(b[:i+1]))
		b = b[i+1:]
	}
	return out
}

func usesCRLF(b []byte) bool {
	return bytes.Contains(b, []byte("\r\n"))
}

func toLF(b []byte) []byte {
	return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
}

func toCRLF(b []byte) []byte {
	return bytes.ReplaceAll(toLF(b), []byte("\n"), []byte("\r\n"))
}

func match(a, b []string) ([]int, bool) {
	m := make([]int, len(a))
	for i := range m {
		m[i] = -1
	}
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		m[pre] = pre
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		m[len(a)-1-suf] = len(b) - 1 - suf
		suf++
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	n, k := len(ma), len(mb)
	if n == 0 || k == 0 {
		return m, true
	}
	if n*k > maxCells {
		return nil, false
	}
	dp := make([]int32, (n+1)*(k+1))
	w := k + 1
	for i := n - 1; i >= 0; i-- {
		for j := k - 1; j >= 0; j-- {
			if ma[i] == mb[j] {
				dp[i*w+j] = dp[(i+1)*w+j+1] + 1
			} else if dp[(i+1)*w+j] >= dp[i*w+j+1] {
				dp[i*w+j] = dp[(i+1)*w+j]
			} else {
				dp[i*w+j] = dp[i*w+j+1]
			}
		}
	}
	i, j := 0, 0
	for i < n && j < k {
		switch {
		case ma[i] == mb[j]:
			m[pre+i] = pre + j
			i++
			j++
		case dp[(i+1)*w+j] >= dp[i*w+j+1]:
			i++
		default:
			j++
		}
	}
	return m, true
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func Merge3(base, ours, theirs []byte) ([]byte, bool) {
	crlf := usesCRLF(ours)
	o := splitLines(toLF(base))
	a := splitLines(toLF(ours))
	b := splitLines(toLF(theirs))
	ma, ok := match(o, a)
	if !ok {
		return nil, false
	}
	mb, ok := match(o, b)
	if !ok {
		return nil, false
	}
	var out []string
	io, ia, ib := 0, 0, 0
	for {
		s := io
		for s < len(o) && !(ma[s] >= 0 && mb[s] >= 0) {
			s++
		}
		ea, eb := len(a), len(b)
		if s < len(o) {
			ea, eb = ma[s], mb[s]
		}
		oc, ac, bc := o[io:s], a[ia:ea], b[ib:eb]
		switch {
		case equal(ac, oc):
			out = append(out, bc...)
		case equal(bc, oc), equal(ac, bc):
			out = append(out, ac...)
		default:
			return nil, false
		}
		if s >= len(o) {
			break
		}
		out = append(out, o[s])
		io, ia, ib = s+1, ea+1, eb+1
	}
	var buf bytes.Buffer
	for _, l := range out {
		buf.WriteString(l)
	}
	res := buf.Bytes()
	if crlf {
		res = toCRLF(res)
	}
	return res, true
}
