package store

import "testing"

// pickByLibrary 第一轮每个库各取一条，再补第二轮，避免一个库刷满候选池。
func TestPickByLibraryRoundRobin(t *testing.T) {
	items := []*Item{
		{ID: "a1", LibraryID: "a"},
		{ID: "a2", LibraryID: "a"},
		{ID: "a3", LibraryID: "a"},
		{ID: "b1", LibraryID: "b"},
		{ID: "b2", LibraryID: "b"},
		{ID: "c1", LibraryID: "c"},
	}
	got := pickByLibrary(items, 4)
	want := []string{"a1", "b1", "c1", "a2"}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].ID != want[i] {
			t.Fatalf("got[%d] = %s, want %s", i, got[i].ID, want[i])
		}
	}
}

func TestPickByLibraryKeepsAllWhenUnderLimit(t *testing.T) {
	items := []*Item{{ID: "a1", LibraryID: "a"}, {ID: "b1", LibraryID: "b"}}
	got := pickByLibrary(items, 20)
	if len(got) != 2 || got[0].ID != "a1" || got[1].ID != "b1" {
		t.Fatalf("unexpected: %+v", got)
	}
}
