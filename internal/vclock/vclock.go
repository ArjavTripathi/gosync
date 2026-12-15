package vclock

import (
	"fmt"
	"sort"
	"strings"
)

type Vector map[string]uint64

type Order int

const (
	Equal Order = iota
	Before
	After
	Concurrent
)

func (o Order) String() string {
	switch o {
	case Equal:
		return "equal"
	case Before:
		return "before"
	case After:
		return "after"
	default:
		return "concurrent"
	}
}

func (v Vector) Clone() Vector {
	out := make(Vector, len(v))
	for k, n := range v {
		if n > 0 {
			out[k] = n
		}
	}
	return out
}

func (v Vector) Bump(id string) Vector {
	out := v.Clone()
	out[id]++
	return out
}

func Merge(a, b Vector) Vector {
	out := a.Clone()
	for k, n := range b {
		if n > out[k] {
			out[k] = n
		}
	}
	return out
}

func Compare(a, b Vector) Order {
	less, greater := false, false
	for k, n := range a {
		m := b[k]
		if n < m {
			less = true
		} else if n > m {
			greater = true
		}
	}
	for k, m := range b {
		if _, ok := a[k]; !ok && m > 0 {
			less = true
		}
	}
	switch {
	case less && greater:
		return Concurrent
	case less:
		return Before
	case greater:
		return After
	default:
		return Equal
	}
}

func (v Vector) String() string {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s:%d", k, v[k]))
	}
	return "{" + strings.Join(parts, ",") + "}"
}
