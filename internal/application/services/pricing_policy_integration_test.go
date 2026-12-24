package services

import (
	"context"
	"testing"
	"time"
)

func TestProposedPricingCannotBeEnabledWithoutTaxAndCardApprovalIntegration(t *testing.T) {
	pool := requireIntegrationDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var enabled, cardApproved bool
	var taxTreatment string
	var serviceBps int
	var issuanceMinor, cardMinor int64
	if err := pool.QueryRow(ctx, `SELECT enabled,card_fee_approved,tax_treatment,service_fee_bps,
		issuance_fee_minor,card_fee_minor FROM billing.ticket_pricing_policies
		WHERE version='proposed-2026-12-v1'`).Scan(&enabled, &cardApproved, &taxTreatment, &serviceBps, &issuanceMinor, &cardMinor); err != nil {
		t.Fatal(err)
	}
	if enabled || cardApproved || taxTreatment != "undetermined" || serviceBps != 1000 || issuanceMinor != 700 || cardMinor != 700 {
		t.Fatalf("proposed rates not safely disabled: enabled=%t cardApproved=%t tax=%s bps=%d issuance=%d card=%d",
			enabled, cardApproved, taxTreatment, serviceBps, issuanceMinor, cardMinor)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE billing.ticket_pricing_policies SET enabled=true WHERE version='proposed-2026-12-v1'`); err == nil {
		t.Fatal("pricing proposal enabled without fiscal or card approval")
	}
}
