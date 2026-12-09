package main

import (
	"context"
	"fmt"

	"github.com/aws/aws-lambda-go/events"
	"github.com/gofrs/uuid"
	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/service/tenant"
)

// createCustomerFromUser is the Cognito post-confirmation trigger. It registers the
// customer using the Cognito "sub" as the customer id (so it equals the Principal id),
// and bootstraps the genesis superadmin when the email is in SUPERADMIN_EMAILS. The
// new user has no organization yet — it creates one or accepts an invite later.
func createCustomerFromUser(ctx context.Context, event events.CognitoEventUserPoolsPostConfirmation) (events.CognitoEventUserPoolsPostConfirmation, error) {
	id := event.Request.UserAttributes["sub"]
	email := event.Request.UserAttributes["email"]

	uid, err := uuid.FromString(id)
	if err != nil {
		return event, fmt.Errorf("invalid Cognito sub %q: %w", id, err)
	}

	if _, err := tenant.RegisterCustomerWithID(ctx, uid, email, event.UserName, auth.IsSuperadminEmail(email)); err != nil {
		return event, fmt.Errorf("failed to register customer for user id: %s, name: %s, email: %s: %w", id, event.UserName, email, err)
	}

	return event, nil
}

func main() {
	adapter.LambdaMain(createCustomerFromUser)
}
