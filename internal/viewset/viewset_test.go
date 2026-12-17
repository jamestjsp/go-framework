package viewset

import (
	"context"
	"html/template"
	"io"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"weak"
)

var pages = fstest.MapFS{
	"layout.html":     {Data: []byte(`<html><head><title>{{block "title" .}}App{{end}}</title></head><body>{{block "content" .}}{{end}}</body></html>`)},
	"cards/post.html": {Data: []byte(`<article><a href="/posts/{{.}}" title="{{.}}">{{.}}</a></article>`)},
	"posts.html":      {Data: []byte(`{{template "layout" .}}{{define "title"}}Posts{{end}}{{define "content"}}{{range .}}{{render "cards.post" .}}{{end}}{{end}}`)},
}

func TestAViewKeepsItsClonesAcrossGarbageCollections(t *testing.T) {
	var clones atomic.Int32
	views, err := New(Options{App: pages, Helpers: func(context.Context) template.FuncMap {
		clones.Add(1)

		return template.FuncMap{}
	}})
	if err != nil {
		t.Fatal(err)
	}

	render := func() {
		if err := views.Render(context.Background(), io.Discard, "posts", []string{"a", "b"}); err != nil {
			t.Fatal(err)
		}
	}
	render()
	before := clones.Load()
	runtime.GC()
	runtime.GC()
	render()

	if after := clones.Load(); after != before {
		t.Errorf("a render after two garbage collections cloned the view %d more times, want 0", after-before)
	}
}

func TestAnIdleCloneReleasesItsRendersContext(t *testing.T) {
	views, err := New(Options{App: pages, Funcs: func(ctx context.Context) template.FuncMap {
		return template.FuncMap{"held": func() context.Context { return ctx }}
	}})
	if err != nil {
		t.Fatal(err)
	}

	type key struct{}
	request := func() weak.Pointer[[64]byte] {
		value := new([64]byte)
		if err := views.Render(context.WithValue(context.Background(), key{}, value), io.Discard, "posts", nil); err != nil {
			t.Fatal(err)
		}

		return weak.Make(value)
	}()
	runtime.GC()

	if request.Value() != nil {
		t.Error("an idle clone still holds the context of the render that last used it")
	}
	runtime.KeepAlive(views)
}
