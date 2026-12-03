package data

import (
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestMoveRequest(t *testing.T) {
	f := setup(t)
	first, removed, second, third := add(t, f, "first"), add(t, f, "removed"), add(t, f, "second"), add(t, f, "third")
	_, err := f.s.DeleteRequest(ctx, f.owner, f.list.ID, removed.ID)
	must(t, err)
	must(t, f.s.Claim(ctx, f.member, f.list.ID, second.ID))
	hidden, err := f.s.AddSurprise(ctx, f.member, f.list.ID, request("hidden"))
	must(t, err)
	for _, caller := range []Identity{f.member, f.other, f.admin, f.outsider} {
		wantErr(t, f.s.MoveRequest(ctx, caller, f.list.ID, third.ID, first.ID, false), ErrMissing)
	}
	for _, unavailable := range []int64{hidden, removed.ID, 0} {
		wantErr(t, f.s.MoveRequest(ctx, f.owner, f.list.ID, unavailable, first.ID, false), ErrMissing)
		wantErr(t, f.s.MoveRequest(ctx, f.owner, f.list.ID, first.ID, unavailable, false), ErrMissing)
	}
	before, err := f.s.ListDetail(ctx, f.owner, f.list.ID, page)
	must(t, err)
	*f.now = f.now.Add(time.Hour)
	must(t, f.s.MoveRequest(ctx, f.owner, f.list.ID, first.ID, third.ID, true))
	must(t, f.s.MoveRequest(ctx, f.owner, f.list.ID, third.ID, second.ID, false))
	must(t, f.s.MoveRequest(ctx, f.owner, f.list.ID, second.ID, third.ID, true))
	after, err := f.s.ListDetail(ctx, f.owner, f.list.ID, page)
	must(t, err)
	if before.Owner.List != after.Owner.List {
		t.Fatal("move changed list metadata")
	}
	for index, beforeIndex := range []int{2, 1, 0} {
		got, want := after.Owner.Items[index], before.Owner.Items[beforeIndex]
		want.Priority = index + 2
		if got != want {
			t.Fatalf("move changed a field other than position: got %+v want %+v", got, want)
		}
	}
	edited := request("edited")
	edited.Priority = -50
	updated, err := f.s.UpdateRequest(ctx, f.owner, f.list.ID, third.ID, edited)
	must(t, err)
	if updated.Priority != 2 || add(t, f, "appended").Priority != 5 {
		t.Fatal("an edit or secret changed the position of a request")
	}
	*f.now = f.now.AddDate(0, 0, 1)
	wantErr(t, f.s.MoveRequest(ctx, f.owner, f.list.ID, third.ID, first.ID, false), ErrArchived)
}

func TestOrderMigration(t *testing.T) {
	issuer := os.Getenv("UW_TEST_LEGACY_ISSUER")
	if issuer == "" {
		issuer = "https://login.example.invalid"
	}
	legacy := filepath.Join(t.TempDir(), "v2.sqlite")
	db, err := sql.Open("sqlite", legacy)
	must(t, err)
	defer db.Close()
	_, err = db.Exec(schema + schemaV2)
	must(t, err)
	_, err = db.Exec(`INSERT INTO users(id,issuer,subject,name) VALUES (1,?,'owner','Owner'),(2,?,'second','Second');
INSERT INTO lists(id,owner_id,name,occasion,created,updated) VALUES (10,1,'Legacy ordering','2099-12-25','created','updated'),(20,1,'Other list','2099-12-26','created','updated');
INSERT INTO list_access(list_id,user_id,role,active) VALUES(10,2,'viewer',1);
INSERT INTO items(id,list_id,creator_id,surprise,name,link,price,note,image,quantity,priority,created,updated,revision,deleted) VALUES
(11,10,1,0,'First in tie','','','','',1,999999,'created','updated',7,0),
(12,10,1,0,'Second in tie','','','','',1,999999,'created','updated',8,0),
(13,10,1,0,'Top wish','','','','',1,1000000,'created','updated',9,0),
(14,10,1,0,'Last wish','','','','',1,1,'created','updated',10,0),
(15,10,1,0,'Removed wish','','','','',1,9,'created','updated',11,1),
(16,10,2,1,'Hidden wish','','','','',1,1000000,'created','updated',12,0),
(21,20,1,0,'Other wish','','','','',1,1000000,'created','updated',13,0);
INSERT INTO claims(item_id,buyer_id,active) VALUES(13,2,1),(15,2,1);
INSERT INTO coordination(id,item_id,actor_id,action,at) VALUES(1,13,2,'bought','at');`, issuer, issuer)
	must(t, err)
	must(t, db.Close())
	raw, err := os.ReadFile(legacy)
	must(t, err)
	if export := os.Getenv("UW_TEST_LEGACY_COPY"); export != "" {
		file, err := os.OpenFile(export, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		must(t, err)
		_, err = file.Write(raw)
		must(t, err)
		must(t, file.Close())
	}
	owner, member := Identity{issuer, "owner"}, Identity{issuer, "second"}
	path := filepath.Join(t.TempDir(), "copy.sqlite")
	must(t, os.WriteFile(path, raw, 0600))
	config := Config{Path: path, Timezone: "UTC", Clock: time.Now}
	clean := filepath.Join(t.TempDir(), "copy-with-no-coordination.sqlite")
	must(t, os.WriteFile(clean, raw, 0600))
	db, err = sql.Open("sqlite", clean)
	must(t, err)
	_, err = db.Exec(`DELETE FROM coordination; DELETE FROM claims; DELETE FROM items WHERE surprise=1;`)
	must(t, err)
	must(t, db.Close())
	cleanConfig := config
	cleanConfig.Path = clean
	cleanStore, err := Open(cleanConfig)
	must(t, err)
	defer cleanStore.Close()
	cleanView := snapshot(t, &fixture{s: cleanStore, owner: owner, list: List{ID: 10}})
	for range 2 {
		store, err := Open(config)
		must(t, err)
		if snapshot(t, &fixture{s: store, owner: owner, list: List{ID: 10}}) != cleanView {
			t.Fatal("coordination changed owner responses after migration")
		}
		own, err := store.ListDetail(ctx, owner, 10, page)
		must(t, err)
		var ids []int64
		var ranks []int
		for _, item := range own.Owner.Items {
			ids = append(ids, item.ID)
			ranks = append(ranks, item.Priority)
			if item.CreatedAt != "created" || item.UpdatedAt != "updated" || item.Revision != item.ID-4 {
				t.Fatal("migration changed request metadata")
			}
		}
		if !reflect.DeepEqual(ids, []int64{13, 11, 12, 14}) || !reflect.DeepEqual(ranks, []int{1, 2, 3, 5}) {
			t.Fatal(ids, ranks)
		}
		other, err := store.ListDetail(ctx, owner, 20, page)
		must(t, err)
		if other.Owner.Items[0].Priority != 1 {
			t.Fatal("positions carried across lists")
		}
		view, err := store.ListDetail(ctx, member, 10, page)
		must(t, err)
		items := view.Member.Items
		if len(items) != 6 || items[0].BuyerID == nil || *items[0].BuyerID != 2 || !items[3].RemovedByOwner || !items[5].Surprise || items[5].Priority != 0 {
			t.Fatal("migration changed coordination visibility")
		}
		var check string
		var events int
		must(t, store.db.QueryRow(`PRAGMA integrity_check`).Scan(&check))
		must(t, store.db.QueryRow(`SELECT count(*) FROM coordination`).Scan(&events))
		must(t, store.Close())
		if check != "ok" || events != 1 {
			t.Fatal(check, events)
		}
	}
	unchanged, err := os.ReadFile(legacy)
	must(t, err)
	if !reflect.DeepEqual(raw, unchanged) {
		t.Fatal("migration modified the backup")
	}
}
