package api_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManagingSuppliers(t *testing.T) {
	h := newHarness(t)
	s := h.shop(0)
	paint := h.must(201, s.buy("POST", "/suppliers", object{
		"code": "PNT", "name": " Desert Paint ", "email": "sales@paint.test", "payment_terms": "30 days",
	})).data()
	path := "/suppliers/" + paint["id"].(string)

	changed := h.must(200, s.buy("PATCH", path, object{"version": 1, "email": "", "tax_number": "100123", "is_active": false})).data()

	assert.Equal(t, "Desert Paint", paint["name"])
	assert.Equal(t, true, paint["is_active"])
	assert.Equal(t, "", changed["email"], "empty text clears a field")
	assert.Equal(t, "30 days", changed["payment_terms"], "a field that was not sent is kept")
	assert.Equal(t, changed, h.must(200, s.buy("GET", path, nil)).data())
	assert.Equal(t, "stale_version", s.buy("PATCH", path, object{"version": 1, "name": "X"}).code())
	assert.Equal(t, 422, s.buy("PATCH", path, object{"version": 2, "name": " "}).Status)
	assert.Equal(t, 422, s.buy("PATCH", path, object{"version": 2, "email": "not an address"}).Status)

	log := h.must(200, s.call(s.Admin, "GET", "/audit-logs?entity_id="+paint["id"].(string), nil))
	require.Len(t, log.list(), 2)
	assert.Equal(t, true, log.list()[0]["after"].(object)["contact_changed"])
	assert.Equal(t, "", log.list()[0]["before"].(object)["tax_number"])
	assert.NotContains(t, log.Raw, "sales@paint.test", "contact details stay out of the permanent log")
}

func TestSuppliersAreUniqueAndSearchable(t *testing.T) {
	h := newHarness(t)
	s := h.shop(0)
	names := func(query string) (found []string) {
		for _, supplier := range h.must(200, s.buy("GET", "/suppliers"+query, nil)).list() {
			found = append(found, supplier["name"].(string))
		}
		return found
	}
	create := func(code, name string) response {
		return s.buy("POST", "/suppliers", object{"code": code, "name": name})
	}

	assert.Equal(t, "duplicate", create("sup-1", "Other").code(), "codes ignore case")
	assert.Equal(t, "duplicate", create("NEW", "gulf   CABLES").code(), "names ignore case and spacing")
	assert.Equal(t, []string{"Gulf Cables"}, names("?q=CABL"))
	assert.Equal(t, []string{"Gulf Cables"}, names("?q=sup-"))
	assert.Empty(t, names("?q=%25"), "a percent sign is not a wildcard")
	assert.Empty(t, names("?q='%20OR%20'1'='1"))
	assert.Empty(t, names("?is_active=false"))
}

func TestOrganizationDetails(t *testing.T) {
	h := newHarness(t)
	acme := h.company("acme")
	engineer := acme.join(h.person("engineer"), "requester")

	changed := h.must(200, acme.call(acme.Admin, "PATCH", "/organization",
		object{"version": 1, "legal_name": "Acme Trading LLC", "tax_number": "100200300"})).data()

	assert.Equal(t, "Acme Trading LLC", changed["legal_name"])
	assert.Equal(t, changed, h.must(200, acme.call(engineer.person, "GET", "/organization", nil)).data())
	assert.Equal(t, "stale_version", acme.call(acme.Admin, "PATCH", "/organization", object{"version": 1, "address": "X"}).code())
	assert.Equal(t, 403, acme.call(engineer.person, "PATCH", "/organization", object{"version": 2, "address": "X"}).Status)
}

// Who may use each part of buying, from the table in LLD section 7.
func TestBuyingPermissions(t *testing.T) {
	h := newHarness(t)
	s := h.shop(10_000)
	receiver := s.join(h.person("receiver"), "receiver")
	outsideManager := s.join(h.person("outside"), "project_manager")
	payer := s.join(h.person("payer"), "payment_recorder")
	s.assign(s.Engineer, s.Manager, receiver)
	order, requisition := s.orderAt("DRAFT", 1_000, 900)
	quotation := h.must(200, s.buy("GET", "/purchase-orders/"+order, nil)).data()["quotation_id"].(string)
	paths := []string{"/suppliers", "/requisitions/" + requisition + "/quotations", "/quotations/" + quotation, "/purchase-orders/" + order}

	for name, c := range map[string]struct {
		who    person
		status []int
	}{
		"buyer":                   {s.Buyer.person, []int{200, 200, 200, 200}},
		"finance":                 {s.Finance.person, []int{200, 200, 200, 200}},
		"project manager":         {s.Manager.person, []int{403, 200, 200, 200}},
		"manager without project": {outsideManager.person, []int{403, 404, 404, 404}},
		"receiver":                {receiver.person, []int{403, 403, 403, 200}},
		"payment recorder":        {payer.person, []int{200, 403, 403, 200}},
		"requester":               {s.Engineer.person, []int{403, 403, 403, 403}},
		"tenant admin":            {s.Admin, []int{403, 403, 403, 403}},
	} {
		for i, path := range paths {
			assert.Equal(t, c.status[i], s.call(c.who, "GET", path, nil).Status, "%s reads %s", name, path)
		}
	}
	for path, body := range map[string]object{
		"/suppliers": {"code": "X", "name": "X"}, "/quotations/" + quotation + "/select": {"reason": "x"},
		"/purchase-orders": {"quotation_id": quotation}, "/purchase-orders/" + order + "/issue": nil,
	} {
		assert.Equal(t, 403, s.call(s.Finance.person, "POST", path, body).Status, path)
	}
	assert.Empty(t, h.must(200, s.call(outsideManager.person, "GET", "/purchase-orders", nil)).list())
	assert.Len(t, h.must(200, s.call(s.Manager.person, "GET", "/purchase-orders?state=DRAFT&project_id="+s.Project, nil)).list(), 1)
	assert.Empty(t, h.must(200, s.buy("GET", "/purchase-orders?state=ISSUED", nil)).list())
}
