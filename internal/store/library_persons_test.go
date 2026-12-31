package store

import (
	"context"
	"testing"
	"time"
)

// library_persons 必须跟着 item_persons 的增删改和 items 换库自动维护。
func TestLibraryPersonsMaterialized(t *testing.T) {
	db := newTestDB(t)
	libA, err := db.UpsertLibrary(context.Background(), "A", "/strm/a", "movies")
	if err != nil {
		t.Fatal(err)
	}
	libB, err := db.UpsertLibrary(context.Background(), "B", "/strm/b", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPersons(context.Background(), []PersonImage{
		{ID: PersonID("演员甲"), Name: "演员甲"},
		{ID: PersonID("演员丙"), Name: "演员丙"},
	}); err != nil {
		t.Fatal(err)
	}

	seed := []*Item{
		{ID: "a1", LibraryID: libA.ID, ParentID: libA.ID, Type: TypeMovie, Name: "a1", SortName: "a1",
			People: `[{"Name":"演员甲","Type":"Actor"},{"Name":"导演乙","Type":"Director"}]`},
		{ID: "a2", LibraryID: libA.ID, ParentID: libA.ID, Type: TypeMovie, Name: "a2", SortName: "a2",
			People: `[{"Name":"演员甲","Type":"Actor"}]`},
		{ID: "b1", LibraryID: libB.ID, ParentID: libB.ID, Type: TypeMovie, Name: "b1", SortName: "b1",
			People: `[{"Name":"演员丙","Type":"Actor"}]`},
	}
	for _, it := range seed {
		it.CreatedAt = time.Unix(100, 0)
		if err := db.UpsertItem(context.Background(), it); err != nil {
			t.Fatal(err)
		}
	}

	list, total, err := db.ListLibraryPersons(context.Background(), libA.ID, "", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(list) != 1 || list[0].Name != "演员甲" {
		t.Fatalf("lib A persons = %d %v, want only 演员甲", total, list)
	}
	if list[0].CreatedAt != 100 {
		t.Fatalf("created_at = %d, want 100", list[0].CreatedAt)
	}

	// 去掉 a1 的演员，a2 还挂着，映射必须保留。
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "a1", LibraryID: libA.ID, ParentID: libA.ID, Type: TypeMovie, Name: "a1", SortName: "a1",
		People: `[{"Name":"导演乙","Type":"Director"}]`, CreatedAt: time.Unix(100, 0),
	}); err != nil {
		t.Fatal(err)
	}
	if _, total, err := db.ListLibraryPersons(context.Background(), libA.ID, "", 0, 50); err != nil || total != 1 {
		t.Fatalf("after a1 update total = %d, %v", total, err)
	}

	// 删掉最后一个引用后映射消失。
	if err := db.DeleteItem(context.Background(), "a2"); err != nil {
		t.Fatal(err)
	}
	if list, total, err := db.ListLibraryPersons(context.Background(), libA.ID, "", 0, 50); err != nil || total != 0 || len(list) != 0 {
		t.Fatalf("after delete total = %d %v, %v", total, list, err)
	}

	// 换库：演员映射跟着条目走。
	if _, err := db.Exec(`UPDATE items SET library_id = ? WHERE id = 'b1'`, libA.ID); err != nil {
		t.Fatal(err)
	}
	if list, total, err := db.ListLibraryPersons(context.Background(), libA.ID, "", 0, 50); err != nil || total != 1 || list[0].Name != "演员丙" {
		t.Fatalf("after move total = %d %v, %v", total, list, err)
	}
	if _, total, err := db.ListLibraryPersons(context.Background(), libB.ID, "", 0, 50); err != nil || total != 0 {
		t.Fatalf("old library should be empty, total = %d, %v", total, err)
	}

	// 搜索和分页。
	if _, total, err := db.ListLibraryPersons(context.Background(), libA.ID, "丙", 0, 50); err != nil || total != 1 {
		t.Fatalf("search total = %d, %v", total, err)
	}
	if list, total, err := db.ListLibraryPersons(context.Background(), libA.ID, "", 1, 50); err != nil || total != 1 || len(list) != 0 {
		t.Fatalf("offset total = %d len = %d, %v", total, len(list), err)
	}
}

// is_actor 翻转时映射要跟着进退。
func TestLibraryPersonsActorFlip(t *testing.T) {
	db := newTestDB(t)
	lib, err := db.UpsertLibrary(context.Background(), "A", "/strm/a", "movies")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPersons(context.Background(), []PersonImage{{ID: PersonID("演员甲"), Name: "演员甲"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "a1", LibraryID: lib.ID, ParentID: lib.ID, Type: TypeMovie, Name: "a1", SortName: "a1",
		People: `[{"Name":"演员甲","Type":"Actor"}]`, CreatedAt: time.Unix(1, 0),
	}); err != nil {
		t.Fatal(err)
	}
	if _, total, err := db.ListLibraryPersons(context.Background(), lib.ID, "", 0, 50); err != nil || total != 1 {
		t.Fatalf("initial total = %d, %v", total, err)
	}
	if _, err := db.Exec(`UPDATE item_persons SET is_actor = 0`); err != nil {
		t.Fatal(err)
	}
	if _, total, err := db.ListLibraryPersons(context.Background(), lib.ID, "", 0, 50); err != nil || total != 0 {
		t.Fatalf("after actor off total = %d, %v", total, err)
	}
	if _, err := db.Exec(`UPDATE item_persons SET is_actor = 1`); err != nil {
		t.Fatal(err)
	}
	if _, total, err := db.ListLibraryPersons(context.Background(), lib.ID, "", 0, 50); err != nil || total != 1 {
		t.Fatalf("after actor on total = %d, %v", total, err)
	}
}
