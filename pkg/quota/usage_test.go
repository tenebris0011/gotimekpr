package quota_test

import (
	"testing"
	"time"

	"github.com/floj/gotimekpr/pkg/config"
	"github.com/floj/gotimekpr/pkg/db"
	"github.com/floj/gotimekpr/pkg/quota"
)

func TestUsageWithoutTrackingToday(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	conf, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	dbq, conn, err := db.Open(t.Context(), conf)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	qm := quota.NewQuotaManager(dbq)

	for _, limit := range []time.Duration{6 * time.Hour, 0} {
		if _, err := qm.SetDateLimitToday(t.Context(), limit); err != nil {
			t.Fatal(err)
		}
		usg, err := qm.GetUsage(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := quota.Usage{Limit: limit, Remaining: limit, Exceeded: limit == 0}
		if usg != want {
			t.Errorf("limit %s: got %+v, want %+v", limit, usg, want)
		}
	}
}
