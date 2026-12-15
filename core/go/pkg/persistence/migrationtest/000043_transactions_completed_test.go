// Copyright contributors to Paladin, an LFDT project
//
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package migrationtest

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestTransactionsCompletedBackfill(t *testing.T) {
	mdb := newMigrationDB(t)
	mdb.migrateTo(t, 42)

	fixtures := []struct {
		name            string
		txID            string
		receipt         bool
		expectCompleted bool
	}{
		{name: "receipt", receipt: true, expectCompleted: true},
		{name: "no receipt"},
	}

	const abiHash = "transactions_completed_test_abi"
	require.NoError(t, mdb.db.Exec(`INSERT INTO abis ("hash", "abi", "created") VALUES (?, ?, ?)`, abiHash, "[]", 0).Error)
	for i := range fixtures {
		f := &fixtures[i]
		f.txID = uuid.NewString()
		require.NoError(t, mdb.db.Exec(
			`INSERT INTO transactions ("id", "created", "type", "submit_mode", "abi_ref", "from") VALUES (?, ?, ?, ?, ?, ?)`,
			f.txID, 0, "private", "auto", abiHash, "sender1",
		).Error, f.name)
		if f.receipt {
			require.NoError(t, mdb.db.Exec(
				`INSERT INTO transaction_receipts ("transaction", "domain", "indexed", "success") VALUES (?, ?, ?, ?)`,
				f.txID, "", 0, true,
			).Error, f.name)
		}
	}

	mdb.migrateTo(t, 43)

	for _, f := range fixtures {
		var completed bool
		require.NoError(t, mdb.db.Raw(`SELECT "completed" FROM transactions WHERE "id" = ?`, f.txID).Row().Scan(&completed), f.name)
		require.Equal(t, f.expectCompleted, completed, f.name)
	}

	txID := uuid.NewString()
	require.NoError(t, mdb.db.Exec(
		`INSERT INTO transactions ("id", "created", "type", "submit_mode", "abi_ref", "from") VALUES (?, ?, ?, ?, ?, ?)`,
		txID, 0, "private", "auto", abiHash, "sender1",
	).Error)
	var completed bool
	require.NoError(t, mdb.db.Raw(`SELECT "completed" FROM transactions WHERE "id" = ?`, txID).Row().Scan(&completed))
	require.False(t, completed, "a new transaction must start incomplete")
}
