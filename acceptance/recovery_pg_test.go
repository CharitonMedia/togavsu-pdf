package acceptance

import (
	"net/http"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

func TestRecoverReplacementOutput(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	file := k.seedPDF(coretest.Staff, k.Open, "exhibit.pdf", synthPDF(3, "Sample v. Placeholder"), false)
	source := k.open(staff, file)["id"].(string)
	out := k.want(k.call(staff, "POST", "/api/host/path_op_extract_pages?wait=true", map[string]any{
		"grant": source, "pageIndexes": []int{0},
	}), http.StatusOK).obj(t)["outputGrant"].(string)
	target := "/api/documents/" + out
	k.want(k.call(staff, "PUT", target+"/working?recovery_from="+source, nil), http.StatusOK)
	for _, doc := range []map[string]any{
		k.want(k.call(staff, "GET", "/api/documents/"+source+"?recover=1", nil), http.StatusOK).obj(t),
		k.want(k.call(staff, "POST", "/api/documents", map[string]any{"file_id": file}), http.StatusOK).obj(t),
	} {
		if doc["id"] != out || doc["dirty"] != true || doc["file_id"] != nil {
			t.Fatalf("recovered output: %v", doc)
		}
	}
	k.Admin.Must(http.StatusOK, "POST", "/api/v1/files/"+file+"/trash", nil)
	k.want(k.call(staff, "GET", target, nil), http.StatusNotFound)
	var recent []map[string]any
	k.want(k.call(staff, "GET", "/api/documents", nil), http.StatusOK).json(t, &recent)
	for _, doc := range recent {
		if doc["id"] == out {
			t.Fatalf("trashed source's recovery output appears in recent documents: %v", doc)
		}
	}
	if page := k.page(coretest.Staff, staff, "/home"); page.Code != http.StatusOK {
		t.Fatalf("PDF home with a trashed source: %d %s", page.Code, page.Body)
	}
	k.Admin.Must(http.StatusOK, "POST", "/api/v1/files/"+file+"/restore", nil)
	k.want(k.call(staff, "POST", target+"/save-as?matter_id="+k.Open, nil), http.StatusCreated)
	got := k.want(k.call(staff, "GET", "/api/documents/"+source+"?recover=1", nil), http.StatusOK).obj(t)
	if got["id"] != source {
		t.Fatalf("published output still replaces its source: %v", got)
	}
}

func TestRecoveryClaimHasOneOwner(t *testing.T) {
	k := installed(t)
	staff := k.ctx(coretest.Staff, "")
	doc := k.open(staff, k.seedPDF(coretest.Staff, k.Open, "exhibit.pdf", synthPDF(1, "Avery Sample"), false))["id"].(string)
	path := "/api/documents/" + doc + "/recovery-claim?tab_id="
	attorney := k.ctx(coretest.Attorney, "")
	k.want(k.call(attorney, "PUT", path+"another-user&take_over=1", nil), http.StatusNotFound)
	k.want(k.call(staff, "PUT", path+"a", nil), http.StatusOK)
	k.want(k.call(staff, "PUT", path+"b", nil), http.StatusConflict)
	k.want(k.call(staff, "DELETE", path+"a", nil), http.StatusOK)
	k.want(k.call(staff, "PUT", path+"b", nil), http.StatusOK)
	k.want(k.call(staff, "PUT", path+"a&take_over=1", nil), http.StatusOK)
	k.want(k.call(staff, "DELETE", path+"b", nil), http.StatusOK)
	k.want(k.call(staff, "PUT", path+"b", nil), http.StatusConflict)
}
