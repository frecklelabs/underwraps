package data

import (
	"bytes"
	"testing"
	"time"
)

func TestProductImageStorageCapacityAndReopen(t *testing.T) {
	f := setup(t)
	var version int
	must(t, f.s.db.QueryRow("PRAGMA user_version").Scan(&version))
	if version != 4 {
		t.Fatal("unexpected base schema")
	}
	var tables int
	must(t, f.s.db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='product_images'").Scan(&tables))
	if tables != 0 {
		t.Fatal("disabled database has an image table")
	}
	must(t, f.s.PrepareProductImages(ctx))
	input := request("Gift")
	input.Image = ""
	jpeg := []byte("bounded fixture")
	_, err := f.s.AddRequestWithImage(ctx, f.other, f.list.ID, input, jpeg)
	wantErr(t, err, ErrMissing)
	var first OwnerItem
	for index := 0; index < 256; index++ {
		item, err := f.s.AddRequestWithImage(ctx, f.owner, f.list.ID, input, jpeg)
		must(t, err)
		if index == 0 {
			first = item
		}
	}
	_, err = f.s.AddRequestWithImage(ctx, f.owner, f.list.ID, input, jpeg)
	wantErr(t, err, ErrProductImageCapacity)
	view, err := f.s.ListDetail(ctx, f.owner, f.list.ID, page)
	must(t, err)
	if view.Owner.Count != 256 {
		t.Fatal("capacity refusal left a partial item")
	}
	_, err = f.s.AddRequest(ctx, f.owner, f.list.ID, input)
	must(t, err)
	must(t, f.s.Close())
	f.s, err = Open(Config{Path: f.path, Timezone: "America/Chicago", Clock: func() time.Time { return *f.now }})
	must(t, err)
	must(t, f.s.PrepareProductImages(ctx))
	must(t, f.s.db.QueryRow("PRAGMA user_version").Scan(&version))
	got, err := f.s.ProductImage(ctx, f.member, f.list.ID, first.ID)
	must(t, err)
	if version != 4 || !bytes.Equal(got, jpeg) {
		t.Fatal("optional table changed the base schema or lost the image")
	}
}
