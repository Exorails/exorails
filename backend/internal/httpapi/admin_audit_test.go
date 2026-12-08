package httpapi

import "testing"

// TestAdminOrgAuditIsRecorded: staff reading a company's audit log leaves
// a trace in the staff audit log, as view-as does.
func TestAdminOrgAuditIsRecorded(t *testing.T) {
	f := newOrgFx(t)
	staff := f.staff()
	before := f.count(`select count(*) from admin_audit_log where action = 'org.audit_view'`)
	if code, out := staff.do("GET", "/v1/admin/orgs/"+f.org.ID+"/audit", nil); code != 200 {
		t.Fatalf("audit: %d %v", code, out)
	}
	if n := f.count(`select count(*) from admin_audit_log where action = 'org.audit_view' and target_id = $1`, f.org.ID); n != before+1 {
		t.Fatalf("staff audit rows: %d", n)
	}
}
