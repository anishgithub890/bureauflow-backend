package api_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// twoLines returns an approved requisition for 2.5 m of cable and 3 lamps, and its line IDs.
func (s shop) twoLines() (id, cable, lamp string) {
	s.h.t.Helper()
	body := requisitionBody(s.Project, s.Category, 1)
	body["lines"] = []object{
		{"description": "Cable", "unit": "m", "quantity": "2.5", "unit_price_minor": 1_000, "tax_rate_bps": 500},
		{"description": "Lamp", "unit": "pcs", "quantity": "3", "unit_price_minor": 2_000, "tax_rate_bps": 500},
	}
	id = s.h.must(201, s.call(s.Engineer.person, "POST", "/requisitions", body)).id()
	r := s.h.must(200, s.submit(s.Engineer.person, id))
	s.h.must(200, s.decide(s.Manager.person, lastTask(r), "approve"))
	lines := r.data()["lines"].([]any)
	return id, lines[0].(object)["id"].(string), lines[1].(object)["id"].(string)
}

func offer(line string, price int64) object {
	return object{"requisition_line_id": line, "unit_price_minor": price, "tax_rate_bps": 500}
}

// ADR 0016: goods copy the requested quantity and unit; a charge is one extra lot.
func TestQuotationTotalsAndCharges(t *testing.T) {
	h := newHarness(t)
	s := h.shop(100_000)
	requisition, cable, lamp := s.twoLines()
	charge := object{"description": "Delivery", "unit_price_minor": 1_500, "tax_rate_bps": 500}

	created := h.must(201, s.buy("POST", "/requisitions/"+requisition+"/quotations", object{
		"supplier_id": s.Supplier, "reference": "Q-77", "valid_until": "2099-01-31",
		"lines": []object{offer(lamp, 1_900), offer(cable, 999)}, "charges": []object{charge},
	})).data()

	lines := created["lines"].([]any)
	require.Len(t, lines, 3)
	first, last := lines[0].(object), lines[2].(object)
	assert.Equal(t, []any{"Cable", "m", "2.500", "GOODS"}, []any{first["description"], first["unit"], first["quantity"], first["kind"]})
	assert.EqualValues(t, 2_498, first["net_minor"], "2.5 x 9.99 rounds up")
	assert.Equal(t, []any{"Delivery", "lot", "1.000", "CHARGE"}, []any{last["description"], last["unit"], last["quantity"], last["kind"]})
	assert.EqualValues(t, 2_498+5_700+1_500, created["net_minor"])
	assert.EqualValues(t, 125+285+75, created["tax_minor"])

	path := "/quotations/" + created["id"].(string)
	patched := h.must(200, s.buy("PATCH", path, object{"version": 1, "charges": []object{}, "valid_until": nil})).data()
	assert.Len(t, patched["lines"], 2, "the goods were not sent, so they stay")
	assert.EqualValues(t, 2_498+5_700, patched["net_minor"])
	assert.NotContains(t, patched, "valid_until", "null removes the date")
	assert.Equal(t, "Q-77", patched["reference"])
	assert.Equal(t, balance{Allocated: 100_000, Reserved: 8_925, Available: 91_075}, s.balance(), "a quotation reserves nothing")
}

func TestQuotationRefusals(t *testing.T) {
	h := newHarness(t)
	s := h.shop(100_000)
	requisition, cable, lamp := s.twoLines()
	other, _ := s.submitted(100)
	inactive := s.supplier("OLD", "Old Supplier")
	h.must(200, s.buy("PATCH", "/suppliers/"+inactive, object{"version": 1, "is_active": false}))
	create := func(requisition string, change object) response {
		body := object{"supplier_id": s.Supplier, "lines": []object{offer(cable, 100)}}
		for key, value := range change {
			body[key] = value
		}
		return s.buy("POST", "/requisitions/"+requisition+"/quotations", body)
	}

	for field, change := range map[string]object{
		"supplier_id":                 {"supplier_id": inactive},
		"lines.0.requisition_line_id": {"lines": []object{offer(uuid.NewString(), 1)}},
		"lines.1.requisition_line_id": {"lines": []object{offer(cable, 1), offer(cable, 2)}},
		"lines.0":                     {"lines": []object{offer(lamp, 9_007_199_254_740_991)}},
		"charges.0.description":       {"charges": []object{{"description": " ", "unit_price_minor": 1, "tax_rate_bps": 0}}},
	} {
		r := create(requisition, change)
		assert.Equal(t, 422, r.Status, field)
		assert.Contains(t, r.Raw, `"field":"`+field+`"`)
	}
	assert.Equal(t, 422, create(requisition, object{"supplier_id": uuid.NewString()}).Status)
	assert.Equal(t, "invalid_state", create(other, nil).code(), "not approved yet")
	assert.Equal(t, 404, create(uuid.NewString(), nil).Status)
	tooMany := make([]object, 6)
	for i := range tooMany {
		tooMany[i] = object{"description": "x", "unit_price_minor": 1, "tax_rate_bps": 0}
	}
	assert.Equal(t, 422, create(requisition, object{"charges": tooMany}).Status)
}

// FR08: an incomplete quotation cannot be recorded, and a recorded one cannot change.
func TestRecordingFixesAQuotation(t *testing.T) {
	h := newHarness(t)
	s := h.shop(100_000)
	requisition, cable, lamp := s.twoLines()
	id := h.must(201, s.buy("POST", "/requisitions/"+requisition+"/quotations",
		object{"supplier_id": s.Supplier, "lines": []object{offer(cable, 100)}})).id()
	record := func(version int) response {
		return s.buy("POST", "/quotations/"+id+"/record", object{"version": version})
	}

	incomplete := record(1)
	assert.Equal(t, "quotation_incomplete", incomplete.code())
	assert.Contains(t, incomplete.Raw, "1 of 2")
	assert.Equal(t, "invalid_state", s.choose(id).code())
	h.must(200, s.buy("PATCH", "/quotations/"+id, object{"version": 1, "lines": []object{offer(cable, 100), offer(lamp, 100)}}))
	assert.Equal(t, "stale_version", record(1).code())
	assert.Equal(t, "RECORDED", h.must(200, record(2)).data()["state"])

	assert.Equal(t, "invalid_state", s.buy("PATCH", "/quotations/"+id, object{"version": 3, "terms": "x"}).code())
	assert.Equal(t, "invalid_state", record(3).code())
}

// FR08: a dearer quotation reserves the difference or is refused; a cheaper one waits.
func TestSelectingMovesTheReservation(t *testing.T) {
	h := newHarness(t)
	s := h.shop(10_000)
	requisition := s.approved(4_000)
	cheap, dear, tooDear := s.quoted(requisition, 3_000), s.quoted(requisition, 9_000), s.quoted(requisition, 10_001)
	state := func(id string) any { return h.must(200, s.buy("GET", "/quotations/"+id, nil)).data()["state"] }

	assert.Equal(t, 422, s.buy("POST", "/quotations/"+cheap+"/select", object{"reason": " "}).Status)
	chosen := h.must(200, s.choose(cheap)).data()
	assert.Equal(t, "best offer", chosen["selection"].(object)["reason"])
	assert.Equal(t, int64(4_000), s.balance().Reserved, "a cheaper offer changes nothing yet")

	h.must(200, s.choose(dear))
	assert.Equal(t, balance{Allocated: 10_000, Reserved: 9_000, Available: 1_000}, s.balance())
	assert.Equal(t, []any{"NOT_SELECTED", "SELECTED"}, []any{state(cheap), state(dear)})

	refused := s.choose(tooDear)
	assert.Equal(t, "budget_exceeded", refused.code())
	assert.EqualValues(t, 1, refused.Body["shortfall_minor"])
	assert.NotContains(t, refused.Body, "available_minor", "N11: buyers may not read budgets")
	assert.Equal(t, "SELECTED", state(dear), "a refusal keeps the earlier choice")

	assert.Equal(t, "invalid_state", s.choose(dear).code())
	h.must(200, s.choose(cheap))
	assert.Equal(t, 3, h.count("quotation_selections", "requisition_id = $1", requisition), "every choice stays on record")
	h.must(200, s.call(s.Engineer.person, "POST", "/requisitions/"+requisition+"/cancel", object{"reason": "x"}))
	assert.Equal(t, balance{Allocated: 10_000, Available: 10_000}, s.balance(), "the extra reservation is released too")
	h.requireLedgerMatches(t)
}

func TestExpiredOrInactiveOffersCannotBeSelected(t *testing.T) {
	h := newHarness(t)
	s := h.shop(10_000)
	requisition := s.approved(1_000)
	dubai, err := time.LoadLocation("Asia/Dubai")
	require.NoError(t, err)
	quote := func(validUntil time.Time) string {
		body := s.quoteBody(requisition, 1_000)
		body["valid_until"] = validUntil.In(dubai).Format(time.DateOnly)
		id := h.must(201, s.buy("POST", "/requisitions/"+requisition+"/quotations", body)).id()
		h.must(200, s.buy("POST", "/quotations/"+id+"/record", object{"version": 1}))
		return id
	}
	yesterday, tomorrow := quote(time.Now().AddDate(0, 0, -1)), quote(time.Now().AddDate(0, 0, 1))

	assert.Equal(t, "quotation_expired", s.choose(yesterday).code())
	h.must(200, s.buy("PATCH", "/suppliers/"+s.Supplier, object{"version": 1, "is_active": false}))
	assert.Contains(t, s.choose(tomorrow).Raw, `"field":"supplier_id"`)
	h.must(200, s.buy("PATCH", "/suppliers/"+s.Supplier, object{"version": 2, "is_active": true}))
	h.must(200, s.choose(tomorrow))
}
