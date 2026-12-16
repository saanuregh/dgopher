package app

import (
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"strings"
	"testing"
	"time"
)

// With DNS SRV chosen the replica set still shows, to be seen and
// cleared.
func TestMongoSRVShowsReplicaSet(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.chooseEngine("MongoDB")
	f.cfg.Host, f.cfg.Mongo.SRV, f.cfg.Mongo.ReplicaSet = "cluster0.ab1cd.mongodb.net", true, "atlas-x"
	f.sync()
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "connection-sheet-mongodb-srv")
	host, _ := tt.Find("Host")
	rs, ok := tt.Find("Replica set")
	if !ok || abs(rs.Y-host.Y) > 2 {
		t.Fatalf("replica set at %v, host at %v", rs, host)
	}
	f.cfg.Mongo.ReplicaSet = ""
	if f.config().Mongo.ReplicaSet != "" {
		t.Fatal("cleared, still saved")
	}
}

// A MongoDB connection's mechanism and read preference load and save as
// they are; a value the file holds that is none of the choices, even
// "Default", stays as written, for Save to refuse.
func TestMongoChoicesRoundTrip(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ auth, read string }{{"SCRAM-SHA-256", "secondaryPreferred"}, {"Default", "Default"}, {"", ""}} {
		a := newTestApp(t)
		cn := addConn(a, db.Config{ID: "m", Name: "m", Engine: db.MongoDB, Host: "h", Env: db.Development,
			Mongo: db.MongoConfig{AuthMechanism: c.auth, ReadPreference: c.read}})
		a.openConnForm(cn)
		got := a.dialogSlots.connForm.Peek().config().Mongo
		if got.AuthMechanism != c.auth || got.ReadPreference != c.read {
			t.Errorf("%+v saved as %q, %q", c, got.AuthMechanism, got.ReadPreference)
		}
	}
	bad := db.Config{ID: "m", Name: "m", Engine: db.MongoDB, Host: "h", Mongo: db.MongoConfig{AuthMechanism: "Default"}}
	if bad.Validate() == nil {
		t.Fatal("Default is taken as a mechanism")
	}
}

// MongoDB's menus read Default when unset, not cut; what it means is in
// their tooltips.
func TestMongoDefaultLabelsFit(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.chooseEngine("MongoDB")
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "polish-mongo")
	for _, name := range []string{"Auth mechanism", "Read preference"} {
		value := ""
		for _, n := range tt.AccessAll() {
			if n.Name == name && n.Value != "" {
				value = n.Value
			}
		}
		if value != "Default" {
			t.Errorf("%s reads %q", name, value)
		}
	}
	if f.config().Mongo.AuthMechanism != "" || f.config().Mongo.ReadPreference != "" {
		t.Fatalf("saved %+v", f.config().Mongo)
	}
	for _, r := range []string{"Default: the server's", "Default: primary"} {
		if !strings.Contains(strings.Join(tooltips(tt), "\n"), r) {
			t.Errorf("no tooltip %q", r)
		}
	}
}
