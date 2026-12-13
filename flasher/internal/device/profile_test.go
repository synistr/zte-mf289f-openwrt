package device

import "testing"

func TestProfilesHaveExactDistinctLayouts(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Profiles() {
		if seen[p.ID] || p.ID == "" || len(p.Partitions) != 20 {
			t.Fatalf("invalid profile %q with %d partitions", p.ID, len(p.Partitions))
		}
		seen[p.ID] = true
		var total int64
		for i, part := range p.Partitions {
			if part.Index != i || part.MTD == "" || part.File == "" || part.ExpectedSize <= 0 {
				t.Fatalf("%s partition %d invalid: %+v", p.ID, i, part)
			}
			total += part.ExpectedSize
		}
		if total != ExpectedTotalBytes {
			t.Fatalf("%s total=%d want %d", p.ID, total, ExpectedTotalBytes)
		}
		root := p.Partitions[p.RootfsMTD]
		if root.ExpectedName != "rootfs" || root.ExpectedSize != RootfsSize || !root.IsNAND {
			t.Fatalf("%s rootfs mismatch: %+v", p.ID, root)
		}
		if p.Partitions[p.ARTMTD].ExpectedName != "0:ART" || p.Partitions[p.UBootMTD].ExpectedName != "0:APPSBL" {
			t.Fatalf("%s critical role mismatch", p.ID)
		}
	}
}

func TestProfileLookup(t *testing.T) {
	for _, id := range []string{MF289F, MF286D} {
		p, ok := ByID(id)
		if !ok {
			t.Fatal(id)
		}
		if q, ok := ByOpenWrtBoard(p.OpenWrtBoard); !ok || q.ID != id {
			t.Fatalf("board lookup for %s failed", id)
		}
		if q, ok := ByOpenWrtBoard(p.OpenWrtProfile); !ok || q.ID != id {
			t.Fatalf("profile lookup for %s failed", id)
		}
		if q, ok := ByStockFirmware(p.StockFirmware); !ok || q.ID != id {
			t.Fatalf("firmware lookup for %s failed", id)
		}
	}
}

func TestCheckStockModel(t *testing.T) {
	for _, p := range Profiles() {
		other := MF289F
		if p.ID == MF289F {
			other = MF286D
		}
		for _, tc := range []struct {
			id, firmware string
			mismatch     bool
		}{
			{"", "", false}, {"", "unknown carrier", false}, {p.ID, p.StockFirmware, false},
			{other, "unrecognized", true}, {other, p.StockFirmware, true},
		} {
			if err := CheckStockModel(p.ID, tc.id, tc.firmware); (err != nil) != tc.mismatch {
				t.Errorf("selected %s, %+v: %v", p.ID, tc, err)
			}
		}
		if err := CheckStockModel(other, "", p.StockFirmware); err == nil {
			t.Error("accepted a different known firmware model")
		}
	}
}
