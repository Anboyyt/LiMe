package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"lime/internal/dto"
	"lime/internal/store"
)

// 本地 NFO 库的 People 只有名字。persons 表里有头像时，列表/详情必须
// 返回 ImageTag，否则客户端不会去请求 /Items/{personId}/Images/Primary。
func TestFillPeopleImagesFromPersonsTable(t *testing.T) {
	env := newTestEnv(t)
	id := store.PersonID("井上もも")
	if err := env.db.UpsertPersons(context.Background(), []store.PersonImage{{
		ID:       id,
		Name:     "井上もも",
		ImageURL: "uploaded:" + id,
	}}); err != nil {
		t.Fatal(err)
	}

	d := &dto.BaseItemDto{People: []dto.PersonDto{{Name: "井上もも", Id: id}}}
	env.api.fillPeopleImages(context.Background(), []*dto.BaseItemDto{d})

	want := imageTag("uploaded:" + id)
	if got := d.People[0].ImageTags["Primary"]; got != want {
		t.Fatalf("ImageTags.Primary = %q, want %q", got, want)
	}
	if got := d.People[0].PrimaryImageTag; got != want {
		t.Fatalf("PrimaryImageTag = %q, want %q", got, want)
	}
}

// 没有头像的演员保持空 tag，不要伪造一个会让客户端 404 的 URL。
func TestFillPeopleImagesSkipsPersonWithoutImage(t *testing.T) {
	env := newTestEnv(t)
	id := store.PersonID("无头像")
	if err := env.db.UpsertPersons(context.Background(), []store.PersonImage{{ID: id, Name: "无头像"}}); err != nil {
		t.Fatal(err)
	}

	d := &dto.BaseItemDto{People: []dto.PersonDto{{Name: "无头像", Id: id, Type: "Actor"}}}
	env.api.fillPeopleImages(context.Background(), []*dto.BaseItemDto{d})
	if d.People[0].ImageTags != nil && d.People[0].ImageTags["Primary"] != "" {
		t.Fatalf("unexpected image tag: %#v", d.People[0].ImageTags)
	}
	if d.People[0].PrimaryImageTag != "" {
		t.Fatalf("unexpected primary image tag: %q", d.People[0].PrimaryImageTag)
	}
}

// 导演头像没有来源，返回 default tag，客户端请求后拿到统一剪影。
func TestFillPeopleImagesDirectorPlaceholder(t *testing.T) {
	env := newTestEnv(t)
	id := store.PersonID("无图导演")
	if err := env.db.UpsertPersons(context.Background(), []store.PersonImage{{ID: id, Name: "无图导演"}}); err != nil {
		t.Fatal(err)
	}

	d := &dto.BaseItemDto{People: []dto.PersonDto{{Name: "无图导演", Id: id, Type: "Director"}}}
	env.api.fillPeopleImages(context.Background(), []*dto.BaseItemDto{d})
	if got := d.People[0].ImageTags["Primary"]; got != "default" {
		t.Fatalf("ImageTags.Primary = %q, want default", got)
	}
	if got := d.People[0].PrimaryImageTag; got != "default" {
		t.Fatalf("PrimaryImageTag = %q, want default", got)
	}
}

// 无头像的人物图片端点返回占位剪影，而不是 404。
func TestServePersonPlaceholder(t *testing.T) {
	h := &Handler{}
	rr := httptest.NewRecorder()
	h.servePersonImageFile(rr, httptest.NewRequest(http.MethodGet, "/", nil),
		&store.PersonImage{ID: "abcdef0123456789abcdef0123456789", Name: "无图"})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("content type = %q", ct)
	}
	if rr.Body.Len() == 0 {
		t.Fatal("empty placeholder body")
	}
}
