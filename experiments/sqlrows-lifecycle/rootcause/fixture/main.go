// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

// Package main is the reduced database/sql.BeginTx crash reproducer.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"

	_ "go.opentelemetry.io/otelc-contrib/test/shared/testdb"
)

func main() {
	db, err := sql.Open("testdb", "")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		log.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		log.Fatal(err)
	}
	fmt.Println("transaction completed")
}
