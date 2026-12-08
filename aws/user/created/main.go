package main

import (
	"context"
	"fmt"

	"github.com/aws/aws-lambda-go/events"
	"github.com/gofrs/uuid"
	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/utils"
)

func createCustomerFromUser(ctx context.Context, event events.CognitoEventUserPoolsPostConfirmation) (events.CognitoEventUserPoolsPostConfirmation, error) {
	id := event.Request.UserAttributes["sub"]
	email := event.Request.UserAttributes["email"]

	c := customer.Customer{
		ID:     uuid.Must(uuid.FromString(id)),
		Email:  email,
		Name:   event.UserName,
		Status: utils.StatusActive,
	}

	if _, err := service.CreateRecord(ctx, customer.CreateSQL, &c, 1); err != nil {
		return event, fmt.Errorf("failed to create customer for user id: %s, name: %s, email: %s: %w", id, event.UserName, email, err)
	}

	return event, nil
}

func main() {
	adapter.LambdaMain(createCustomerFromUser)
}
