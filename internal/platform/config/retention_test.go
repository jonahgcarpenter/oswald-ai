package config

import (
	"testing"
	"time"
)

func TestDefaultRetentionPolicy(t *testing.T) {
	policy := DefaultRetentionPolicy()
	if policy.SessionInactivity != 12*time.Hour || policy.PendingDeliveryTimeout != 15*time.Minute || policy.MaintenanceInterval != time.Hour || policy.BatchSize != 100 {
		t.Fatal("unexpected retention bounds")
	}
	if DefaultSessionPruneAfter != 14*24*time.Hour {
		t.Fatal("unexpected default session prune retention")
	}
}
