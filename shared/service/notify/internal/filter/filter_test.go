package filter

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const form = `{"id":"e1","type":"form.submitted","orgId":"o","data":{"page":{"id":"p1","name":"Contact"},"submission":{"fields":{"email":"a@b.c","topics":["x","y"]}}}}`
const click = `{"id":"e2","type":"link.clicked","orgId":"o","data":{"key":"abc","country":"US","device":"mobile","qr":"flyer","utmSource":"news"}}`

func TestMatch(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		expr, event string
		want        bool
	}{
		{"", form, true},
		{`event.type == "form.submitted"`, form, true},
		{`data.page.name == "Contact"`, form, true},
		{`data.page.name.startsWith("Sales")`, form, false},
		{`"topics" in data.submission.fields && "x" in data.submission.fields.topics`, form, true},
		{`data.submission.fields.email.endsWith("@b.c")`, form, true},
		{`data.country in ["US", "CA"] && data.device == "mobile"`, click, true},
		{`has(data.qr)`, click, true},
		{`has(data.qr)`, form, false},
		{`data.utmSource == "ads"`, click, false},
	}
	for _, c := range cases {
		got, err := Match(ctx, c.expr, []byte(c.event))
		require.NoError(t, err, c.expr)
		assert.Equal(t, c.want, got, c.expr)
	}
}

func TestValidate(t *testing.T) {
	assert.NoError(t, Validate(`data.page.name == "x"`))
	assert.Error(t, Validate(`data.page.name ==`), "syntax")
	assert.Error(t, Validate(`1 + 2`), "not a boolean")
	assert.Error(t, Validate(`nosuchvar == 1`), "undeclared variable")
	assert.Error(t, Validate(strings.Repeat("a", MaxLength+1)))
}

func TestMatchRuntimeErrors(t *testing.T) {
	// a missing key is a runtime error, reported (the worker logs it as a failed delivery)
	_, err := Match(context.Background(), `data.nope == "x"`, []byte(form))
	assert.Error(t, err)
	// a dyn expression that turns out not to be a bool
	_, err = Match(context.Background(), `data.page.name`, []byte(form))
	assert.Error(t, err)
}
