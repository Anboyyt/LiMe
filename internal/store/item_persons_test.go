package store

import (
	"context"
	"testing"
	"time"
)

func seedLibrary(t *testing.T, db *DB) {
	t.Helper()
	if _, err := db.Exec(
		`INSERT INTO libraries (id, name, path, kind, created_at) VALUES ('lib','测试','/strm','movies',?)`,
		time.Now().Unix(),
	); err != nil {
		t.Fatal(err)
	}
}

func TestItemPersonsIndexAndFilter(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	if err := db.EnsureItemPersonsIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	for id, people := range map[string]string{
		"m1": `[{"Name":"Tom Hanks"}]`,
		"m2": `[{"Name":"其他演员"}]`,
	} {
		if err := db.UpsertItem(context.Background(), &Item{
			ID: id, LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
			Name: id, SortName: id, People: people, CreatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}

	items, total, err := db.QueryItems(context.Background(), ItemQuery{Persons: []string{"tom hanks"}})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(items) != 1 || items[0].ID != "m1" {
		t.Fatalf("person filter = %d/%v", total, items)
	}

	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "m1", SortName: "m1", People: `[{"Name":"新演员"}]`, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, total, _ = db.QueryItems(context.Background(), ItemQuery{Persons: []string{"Tom Hanks"}}); total != 0 {
		t.Fatalf("old person still matches: %d", total)
	}
	if _, total, _ = db.QueryItems(context.Background(), ItemQuery{Persons: []string{"新演员"}}); total != 1 {
		t.Fatalf("new person not indexed: %d", total)
	}
}

// 演员 JSON 里出现大小写不同的同名条目时，UPSERT 触发的触发器曾报
// UNIQUE constraint failed，导致整个条目写入失败、演员索引缺失。
func TestItemPersonsIndexDedupesCaseVariants(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	if err := db.EnsureItemPersonsIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i, people := range []string{
		`[{"Name":"X"},{"Name":"x"}]`,
		`[{"Name":"X"},{"Name":"y"}]`,
		`[{"Name":"X"},{"Name":"x"}]`,
	} {
		if err := db.UpsertItem(context.Background(), &Item{
			ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
			Name: "m1", SortName: "m1", People: people, CreatedAt: time.Now(),
		}); err != nil {
			t.Fatalf("upsert %d: %v", i, err)
		}
	}
	var got int
	if err := db.QueryRow(`SELECT COUNT(*) FROM item_persons WHERE item_id='m1'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != 1 {
		t.Fatalf("item_persons rows = %d, want 1", got)
	}
}

func TestListPersonsOnlyActors(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	for id, people := range map[string]string{
		"m1": `[{"Name":"演员甲","Type":"Actor"},{"Name":"导演乙","Type":"Director"}]`,
		"m2": `[{"Name":"导演乙","Type":"Actor"}]`,
	} {
		if err := db.UpsertItem(context.Background(), &Item{
			ID: id, LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
			Name: id, SortName: id, People: people, CreatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.UpsertPersons(context.Background(), []PersonImage{
		{ID: PersonID("演员甲"), Name: "演员甲"},
		{ID: PersonID("导演乙"), Name: "导演乙"},
		{ID: PersonID("纯导演"), Name: "纯导演"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m3", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "m3", SortName: "m3", People: `[{"Name":"纯导演","Type":"Director"}]`, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	list, total, err := db.ListPersons(context.Background(), "", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, p := range list {
		got[p.Name] = true
	}
	if !got["演员甲"] || !got["导演乙"] {
		t.Fatalf("actor credits missing: %v", got)
	}
	if got["纯导演"] {
		t.Fatalf("director-only person should be hidden: %v", got)
	}
	if total != 2 {
		t.Fatalf("total = %d, want 2", total)
	}
}

func TestBackfillItemPersonActors(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "m1", SortName: "m1",
		People:    `[{"Name":"演员甲","Type":"Actor"},{"Name":"导演乙","Type":"Director"}]`,
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	// 模拟老库：迁移把已有行默认成演员。
	if _, err := db.Exec(`UPDATE item_persons SET is_actor = 1`); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting(context.Background(), itemPersonsActorBackfillKey, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.BackfillItemPersonActors(context.Background()); err != nil {
		t.Fatal(err)
	}
	var actor, director int
	if err := db.QueryRow(`SELECT is_actor FROM item_persons WHERE item_id='m1' AND name_lower='演员甲'`).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT is_actor FROM item_persons WHERE item_id='m1' AND name_lower='导演乙'`).Scan(&director); err != nil {
		t.Fatal(err)
	}
	if actor != 1 || director != 0 {
		t.Fatalf("actor=%d director=%d", actor, director)
	}
}

func TestBackfillItemPersons(t *testing.T) {
	db := newTestDB(t)
	seedLibrary(t, db)
	// 触发器创建前写入，模拟老库升级。
	if err := db.UpsertItem(context.Background(), &Item{
		ID: "m1", LibraryID: "lib", ParentID: "lib", Type: TypeMovie,
		Name: "m1", SortName: "m1", People: `[{"Name":"老演员"}]`, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	// 模拟老库：触发器不存在时写入的行没有进 item_persons。
	if _, err := db.Exec(`DELETE FROM item_persons`); err != nil {
		t.Fatal(err)
	}
	n, err := db.BackfillItemPersons(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("backfilled = %d, want 1", n)
	}
	var got int
	if err := db.QueryRow(`SELECT COUNT(*) FROM item_persons WHERE item_id='m1'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != 1 {
		t.Fatalf("item_persons rows = %d", got)
	}
}
