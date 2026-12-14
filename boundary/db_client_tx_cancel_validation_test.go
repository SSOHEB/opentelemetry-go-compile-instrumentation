//go:build integration

package test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otelc-contrib/test/testutil"
)

func TestDBClientTxCanceledWithoutFollowup(t *testing.T) {
	testutil.Build(t, "", "dbclient", "go", "build", "-a", "-trimpath")
	f := testutil.NewTestFixture(t)
	f.Run("dbclient", "-op=tx-canceled-no-next")
	query := testutil.RequireSpan(t, f.Traces(), testutil.IsClient, testutil.HasAttribute(string(semconv.DBOperationNameKey), "SELECT"))
	rows := requireRowsSpan(t, f.Traces(), query, "rows SELECT testdb", 1)
	require.Equal(t, ptrace.StatusCodeError, rows.Status().Code())
	require.Less(t, rows.EndTimestamp()-rows.StartTimestamp(), pcommon.Timestamp(250*time.Millisecond), "transaction cancellation should close the rows span before deferred Close")
}
