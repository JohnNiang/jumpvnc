package main

import (
	"context"
	"testing"

	"github.com/egoist/mygo"
)

func TestViewerSuppressesLocalMenuOnFiles(t *testing.T) {
	event := &mygo.ContextMenuEvent{SelectionText: "test.txt"}
	filterViewerContextMenu(event)
	if !event.DefaultPrevented() {
		t.Fatal("viewer offered a web view menu over a file name")
	}
}

func TestViewerContextMenuKeepsOnlyTextEditing(t *testing.T) {
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{ID: mygo.ContextMenuReload, Label: "重新加载"},
		{ID: mygo.ContextMenuSearchWeb},
		{ID: mygo.ContextMenuShare},
		{ID: "WKMenuItemIdentifierTranslate"},
		{ID: mygo.ContextMenuCopy},
		{ID: mygo.ContextMenuPaste},
	})
	event := &mygo.ContextMenuEvent{Menu: menu, Editable: true}
	filterViewerContextMenu(event)
	if event.DefaultPrevented() {
		t.Fatal("viewer blocked the text editing menu")
	}
	for _, item := range menu.Items() {
		want := item.ID == mygo.ContextMenuCopy || item.ID == mygo.ContextMenuPaste
		if item.IsVisible() != want {
			t.Errorf("menu item %q visibility = %t, want %t", item.ID, item.IsVisible(), want)
		}
	}
}

func TestClosingTabPreservesOtherDesktop(t *testing.T) {
	newSession := func() *session {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		return &session{ctx: ctx, cancel: cancel}
	}
	first, second := newSession(), newSession()
	tabA, tabB := new(mygo.Page), new(mygo.Page)
	viewer := &Viewer{sessions: map[*mygo.Page]*viewerSession{
		tabA: {desktop: &Desktop{current: first}},
		tabB: {desktop: &Desktop{current: second}},
	}}

	viewer.detach(tabA)
	viewer.detach(tabA)
	viewer.closing.Wait()
	if first.ctx.Err() == nil || viewer.sessions[tabA] != nil {
		t.Fatal("closed tab retained its desktop")
	}
	if second.ctx.Err() != nil || viewer.sessions[tabB].desktop.current != second {
		t.Fatal("closing a tab interrupted its neighbor")
	}
}

func TestExitCountsOnlyConnectedDesktops(t *testing.T) {
	m := Manager{tabs: []*workspaceTab{{}, {serverID: "pending"}, {serverID: "connected", online: true}, {serverID: "connected2", online: true}}}
	if got := m.connectedDesktops(); got != 2 {
		t.Fatalf("counted %d active desktops, want 2", got)
	}
}
