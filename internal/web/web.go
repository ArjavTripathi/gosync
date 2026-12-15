package web

import (
	"embed"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strings"
	"time"
)

//go:embed static
var files embed.FS

func Static() fs.FS {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic(err)
	}
	return sub
}

func Viewer() ([]byte, error) {
	return files.ReadFile("static/viewer.html")
}

type Progress struct {
	Page   int
	Pages  int
	Device string
	When   time.Time
}

type Item struct {
	Path     string
	Size     int64
	Progress *Progress
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

func IsPDF(p string) bool {
	return strings.EqualFold(path.Ext(p), ".pdf")
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

var indexTmpl = template.Must(template.New("index.html").Funcs(template.FuncMap{
	"href": func(p string) string {
		if IsPDF(p) {
			return "/view/" + escapePath(p)
		}
		return "/files/" + escapePath(p)
	},
	"size": size,
	"ago":  ago,
	"pct": func(p *Progress) int {
		if p.Pages <= 0 {
			return 0
		}
		return p.Page * 100 / p.Pages
	},
}).ParseFS(files, "static/index.html"))

func RenderIndex(w io.Writer, items []Item) error {
	return indexTmpl.Execute(w, items)
}
