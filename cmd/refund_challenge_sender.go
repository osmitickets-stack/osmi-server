//go:build !a5_isolated_stripe

package main

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/email"
)

func newRefundChallengeSender(ctx context.Context) (services.RefundGuestChallengeSender, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion("us-east-1"))
	if err != nil {
		return nil, err
	}
	client := sesv2.NewFromConfig(cfg, func(options *sesv2.Options) { options.Retryer = aws.NopRetryer{} })
	sender := email.NewSESAPIClient(client)
	if err := sender.ValidateConfig(); err != nil {
		return nil, err
	}
	return sender, nil
}
