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

package signer

import (
	"os"
	"path"
	"testing"

	pb "github.com/LFDT-Paladin/paladin/domains/zeto/pkg/proto"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner/zetosignerapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// The circuit name in a proving request comes from the pool's on-chain config. Artifacts that exist outside the
// configured directories must not be loadable through a relative name.
func TestLoadCircuitRejectsNamesOutsideArtifactDirs(t *testing.T) {
	root := t.TempDir()
	circuitsDir := path.Join(root, "circuits")
	require.NoError(t, os.MkdirAll(circuitsDir, 0755))
	// a complete, loadable set of artifacts, one level above the configured directory
	require.NoError(t, os.Mkdir(path.Join(root, "evil_js"), 0755))
	require.NoError(t, os.WriteFile(path.Join(root, "evil_js", "evil.wasm"), testWasm, 0644))
	require.NoError(t, os.WriteFile(path.Join(root, "evil.zkey"), []byte("test"), 0644))

	config := &zetosignerapi.SnarkProverConfig{CircuitsDir: circuitsDir, ProvingKeysDir: circuitsDir}
	for _, name := range []string{"../evil", "..", "", "a/b", "evil.zkey"} {
		_, _, err := loadCircuit(t.Context(), "", name, config)
		assert.ErrorContains(t, err, "PD210171", "%q", name)
	}
}

func TestDecodeProvingRequestNilCircuit(t *testing.T) {
	payload, err := proto.Marshal(&pb.ProvingRequest{Common: &pb.ProvingRequestCommon{}})
	require.NoError(t, err)
	_, _, err = decodeProvingRequest(t.Context(), payload)
	assert.ErrorContains(t, err, "PD210173")
}
