package ui

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/gdamore/tcell/v3"
)

func TestSearchScrollbarTrackDragWheelAndCollapse(t *testing.T) {
	a, _ := testApp(t)
	insertSource(a, "unsaved editor content")
	head, version := a.view().Head(), a.view().Doc.Buffer.Version
	a.workspaceSearch()
	a.search.query = "needle"
	for file := 0; file < 8; file++ {
		for line := 0; line < 20; line++ {
			a.search.results = append(a.search.results, searchHit{Path: filepath.Join(a.root, fmt.Sprintf("%d.txt", file)), Line: line, Text: "needle", End: 6})
		}
	}
	selected := a.search.selected
	bar := findContentBar(t, a, "search", 0)
	click(a, bar.X, bar.Y+bar.H-1)
	if a.search.top == 0 || a.focus != "search" || a.search.selected != selected || a.view().Head() != head || a.view().Doc.Buffer.Version != version || a.modal != nil {
		t.Fatal("track click failed or opened/changed a result", a.search.top, a.focus)
	}
	bar = findContentBar(t, a, "search", 0)
	start, _ := scrollbarThumb(bar.H, bar.Total, *bar.Top)
	a.mouse(tcell.NewEventMouse(bar.X, bar.Y+start, tcell.Button1, 0))
	a.draw()
	a.mouse(tcell.NewEventMouse(bar.X+10, bar.Y-100, tcell.Button1, 0))
	a.draw()
	a.mouse(tcell.NewEventMouse(bar.X+10, bar.Y-100, 0, 0))
	if a.search.top != 0 || a.scrollDrag != nil {
		t.Fatal("drag to top failed")
	}
	bar = findContentBar(t, a, "search", 0)
	a.mouse(tcell.NewEventMouse(bar.X, bar.Y, tcell.Button1, 0))
	a.draw()
	a.mouse(tcell.NewEventMouse(bar.X, bar.Y+1000, tcell.Button1, 0))
	a.draw()
	a.mouse(tcell.NewEventMouse(bar.X, bar.Y+1000, 0, 0))
	if a.search.top != len(a.searchRows())-bar.H {
		t.Fatal("drag to bottom failed", a.search.top)
	}
	a.mouse(tcell.NewEventMouse(bar.X-1, bar.Y, tcell.WheelDown, 0))
	a.draw()
	if a.search.top != len(a.searchRows())-bar.H {
		t.Fatal("wheel overscrolled last page")
	}
	a.search.collapsed = map[string]bool{}
	for _, h := range a.search.results {
		a.search.collapsed[h.Path] = true
	}
	a.draw()
	if a.search.top != 0 {
		t.Fatal("collapse did not clamp scrolling", a.search.top)
	}
	for _, bar := range a.scrollbars {
		if bar.Kind == "search" {
			t.Fatal("short list has scrollbar")
		}
	}
}
