package main

import (
	"context"
	"errors"
	"testing"
)

var bg = context.Background()

func mk(t *testing.T, s *Store, parent int64, kind, title string) Page {
	t.Helper()
	p, err := s.createPage(bg, parent, kind, title)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func ids(ps []Page) []int64 {
	out := make([]int64, len(ps))
	for i, p := range ps {
		out[i] = p.ID
	}
	return out
}

func TestNewPageIsHidden(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "werk", "Ring")
	if p.Visible || p.Slug != "ring" || p.Position != 0 {
		t.Fatalf("%+v", p)
	}
	pub, err := s.isPublic(bg, p.ID)
	if err != nil || pub {
		t.Fatalf("public=%v err=%v", pub, err)
	}
}

func TestCreateRejectsEmptyTitle(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.createPage(bg, 1, "werk", "   "); err == nil {
		t.Fatal("want error")
	}
}

func TestMoveBelowDescendantFails(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "A")
	b := mk(t, s, a.ID, "category", "B")
	c := mk(t, s, b.ID, "category", "C")
	if err := s.movePage(bg, a.ID, c.ID, 0); !errors.Is(err, ErrCycle) {
		t.Fatalf("got %v", err)
	}
	if err := s.movePage(bg, a.ID, a.ID, 0); !errors.Is(err, ErrCycle) {
		t.Fatalf("self move: %v", err)
	}
}

func TestMoveRootFails(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "A")
	if err := s.movePage(bg, 1, a.ID, 0); !errors.Is(err, ErrRoot) {
		t.Fatalf("got %v", err)
	}
}

func TestMoveKeepsSubtree(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "A")
	b := mk(t, s, 1, "category", "B")
	c := mk(t, s, a.ID, "werk", "C")
	if err := s.movePage(bg, a.ID, b.ID, 0); err != nil {
		t.Fatal(err)
	}
	kids, _ := s.children(bg, a.ID, true)
	if len(kids) != 1 || kids[0].ID != c.ID {
		t.Fatalf("a's children: %v", ids(kids))
	}
	under, _ := s.children(bg, b.ID, true)
	if len(under) != 1 || under[0].ID != a.ID {
		t.Fatalf("b's children: %v", ids(under))
	}
}

func TestPositionsStayDense(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "A")
	b := mk(t, s, 1, "category", "B")
	c := mk(t, s, 1, "category", "C")
	d := mk(t, s, a.ID, "werk", "D")
	if err := s.movePage(bg, b.ID, a.ID, 0); err != nil {
		t.Fatal(err)
	}
	root, _ := s.children(bg, 1, true)
	for i, p := range root {
		if p.Position != i {
			t.Fatalf("root positions: %+v", root)
		}
	}
	if got := ids(root); len(got) != 2 || got[0] != a.ID || got[1] != c.ID {
		t.Fatalf("root order: %v", got)
	}
	under, _ := s.children(bg, a.ID, true)
	if got := ids(under); len(got) != 2 || got[0] != b.ID || got[1] != d.ID {
		t.Fatalf("a order: %v", got)
	}
	// reorder inside the same parent
	if err := s.movePage(bg, c.ID, 1, 0); err != nil {
		t.Fatal(err)
	}
	root, _ = s.children(bg, 1, true)
	if got := ids(root); got[0] != c.ID || got[1] != a.ID {
		t.Fatalf("after reorder: %v", got)
	}
}

func TestHiddenParentHidesChild(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "A")
	b := mk(t, s, a.ID, "werk", "B")
	s.setVisible(bg, b.ID, true)
	if pub, _ := s.isPublic(bg, b.ID); pub {
		t.Fatal("child of a hidden page must not be public")
	}
	s.setVisible(bg, a.ID, true)
	if pub, _ := s.isPublic(bg, b.ID); !pub {
		t.Fatal("child must be public when all ancestors are visible")
	}
}

func TestAncestorsAndSubtree(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "A")
	b := mk(t, s, a.ID, "category", "B")
	c := mk(t, s, b.ID, "werk", "C")
	anc, _ := s.ancestors(bg, c.ID)
	if got := ids(anc); len(got) != 3 || got[0] != 1 || got[1] != a.ID || got[2] != b.ID {
		t.Fatalf("ancestors: %v", got)
	}
	sub, _ := s.subtree(bg, a.ID)
	if len(sub) != 3 {
		t.Fatalf("subtree: %v", ids(sub))
	}
}

func TestSetTitleUpdatesSlug(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "werk", "Alt")
	if err := s.setTitle(bg, a.ID, "Neu & Schön"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.page(bg, a.ID)
	if got.Title != "Neu & Schön" || got.Slug != "neu-schoen" {
		t.Fatalf("%+v", got)
	}
}

func TestPageNotFound(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.page(bg, 12345); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestTreeIncludesHidden(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "A")
	mk(t, s, a.ID, "werk", "B")
	tree, err := s.tree(bg)
	if err != nil {
		t.Fatal(err)
	}
	if tree.Page.ID != 1 || len(tree.Children) != 1 || len(tree.Children[0].Children) != 1 {
		t.Fatalf("%+v", tree)
	}
}

func TestPageNamesAreUniquePerLevel(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "Schmuck")
	b := mk(t, s, 1, "category", "Bilder")
	mk(t, s, a.ID, "werk", "Ring")
	if _, err := s.createPage(bg, a.ID, "werk", "ring"); !errors.Is(err, ErrPageNameTaken) {
		t.Fatalf("same name on one level: %v", err)
	}
	other := mk(t, s, b.ID, "werk", "Ring")
	if other.Path != "/bilder/ring" {
		t.Fatalf("same name on another level: %q", other.Path)
	}
	if err := s.movePage(bg, other.ID, a.ID, 0); !errors.Is(err, ErrPageNameTaken) {
		t.Fatalf("move onto a taken name: %v", err)
	}
	third := mk(t, s, a.ID, "werk", "Kette")
	if err := s.setTitle(bg, third.ID, "RING"); !errors.Is(err, ErrPageNameTaken) {
		t.Fatalf("rename onto a taken name: %v", err)
	}
	if err := s.setTitle(bg, third.ID, "Kette"); err != nil {
		t.Fatalf("same title again: %v", err)
	}
}

func TestReservedTopLevelNames(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.createPage(bg, 1, "category", "Edit"); !errors.Is(err, ErrPageNameTaken) {
		t.Fatalf("create: %v", err)
	}
	a := mk(t, s, 1, "category", "Schmuck")
	e := mk(t, s, a.ID, "werk", "Login")
	if err := s.movePage(bg, e.ID, 1, 0); !errors.Is(err, ErrPageNameTaken) {
		t.Fatalf("move: %v", err)
	}
	if _, err := s.createPage(bg, a.ID, "werk", "Edit"); err != nil {
		t.Fatalf("a reserved name is fine below a page: %v", err)
	}
}

func TestPathFollowsRenameAndMove(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "Schmuck")
	r := mk(t, s, a.ID, "category", "Ringe")
	p := mk(t, s, r.ID, "werk", "Eichenstein")
	b := mk(t, s, 1, "category", "Bilder")
	path := func(id int64) string { x, _ := s.page(bg, id); return x.Path }
	if path(p.ID) != "/schmuck/ringe/eichenstein" {
		t.Fatalf("%q", path(p.ID))
	}
	if err := s.setTitle(bg, a.ID, "Goldschmiede"); err != nil {
		t.Fatal(err)
	}
	if path(p.ID) != "/goldschmiede/ringe/eichenstein" {
		t.Fatalf("after rename: %q", path(p.ID))
	}
	if err := s.movePage(bg, r.ID, b.ID, 0); err != nil {
		t.Fatal(err)
	}
	if path(r.ID) != "/bilder/ringe" || path(p.ID) != "/bilder/ringe/eichenstein" {
		t.Fatalf("after move: %q %q", path(r.ID), path(p.ID))
	}
	got, err := s.pageByPath(bg, "/bilder/ringe/eichenstein")
	if err != nil || got.ID != p.ID {
		t.Fatalf("lookup: %v %v", got.ID, err)
	}
}

func TestRestoreRefusesTakenName(t *testing.T) {
	s := newTestStore(t)
	a := mk(t, s, 1, "category", "Schmuck")
	p := mk(t, s, a.ID, "werk", "Ring")
	if _, err := s.trashPage(bg, p.ID); err != nil {
		t.Fatal(err)
	}
	mk(t, s, a.ID, "werk", "Ring")
	if err := s.restore(bg, "page", p.ID); !errors.Is(err, ErrPageNameTaken) {
		t.Fatalf("restore onto a taken name: %v", err)
	}
	if _, err := s.pageByPath(bg, "/schmuck/ring"); err != nil {
		t.Fatalf("the live page keeps its address: %v", err)
	}
}

func TestMenuSymbol(t *testing.T) {
	s := newTestStore(t)
	p := mk(t, s, 1, "category", "Schmuck")
	if err := s.setIcon(bg, p.ID, " 💎 "); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.page(bg, p.ID); got.Icon != "💎" {
		t.Fatalf("icon %q", got.Icon)
	}
	for _, bad := range []string{"abc", "7", "<b>", "💎 💎", "💎💎💎💎💎💎💎💎💎"} {
		if err := s.setIcon(bg, p.ID, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q must be refused: %v", bad, err)
		}
	}
	if err := s.setIcon(bg, p.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.page(bg, p.ID); got.Icon != "" {
		t.Fatalf("symbol not removed: %q", got.Icon)
	}
}
