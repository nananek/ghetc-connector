package gitproxy

import (
	"strings"
	"testing"
)

func pktLine(s string) string {
	return pktLineBytes([]byte(s))
}

func pktLineBytes(data []byte) string {
	return hex4(len(data)+4) + string(data)
}

func hex4(n int) string {
	const digits = "0123456789abcdef"
	return string([]byte{
		digits[(n>>12)&0xf], digits[(n>>8)&0xf], digits[(n>>4)&0xf], digits[n&0xf],
	})
}

func TestParseRefUpdatesMultipleRefs(t *testing.T) {
	old1 := strings.Repeat("a", 40)
	new1 := strings.Repeat("b", 40)
	old2 := strings.Repeat("c", 40)
	new2 := strings.Repeat("d", 40)
	body := pktLine(old1+" "+new1+" refs/heads/main\x00report-status side-band-64k\n") +
		pktLine(old2+" "+new2+" refs/heads/feature/x\n") +
		"0000" + "PACKdata"
	updates, err := ParseRefUpdates([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 2 {
		t.Fatalf("updates = %+v", updates)
	}
	if updates[0].OldOID != old1 || updates[0].NewOID != new1 || updates[0].Ref != "refs/heads/main" || updates[0].Force {
		t.Fatalf("first update = %+v", updates[0])
	}
	if updates[1].OldOID != old2 || updates[1].NewOID != new2 || updates[1].Ref != "refs/heads/feature/x" {
		t.Fatalf("second update = %+v", updates[1])
	}
}

func TestParseRefUpdatesCreateDeleteAndForceCapability(t *testing.T) {
	zero := strings.Repeat("0", 40)
	oid := strings.Repeat("1", 40)
	body := pktLine(zero+" "+oid+" refs/heads/new\x00report-status force\n") +
		pktLine(oid+" "+zero+" refs/heads/old\n") + "0000"
	updates, err := ParseRefUpdates([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 2 || !updates[0].Force || !isZeroOID(updates[0].OldOID) || updates[1].Force || !isZeroOID(updates[1].NewOID) {
		t.Fatalf("updates = %+v", updates)
	}
}

func TestParseRefUpdatesRejectsMalformed(t *testing.T) {
	oid := strings.Repeat("1", 40)
	bad := []string{
		"",
		"0000",
		"zzzz",
		"0010abc",
		pktLine("short " + oid + " refs/heads/main\n"),
		pktLine("not-an-oid " + oid + " refs/heads/main\n"),
		pktLine(oid + " " + oid + " heads/main\n"),
		pktLine(oid + " " + oid + " refs/heads/bad..name\n"),
		pktLine(oid + " " + oid + " refs/heads/bad name\n"),
		pktLine(oid+" "+oid+" refs/heads/main\n") + "00010",
	}
	for _, body := range bad {
		if _, err := ParseRefUpdates([]byte(body)); err == nil {
			t.Errorf("malformed body accepted: %q", body)
		}
	}
}
