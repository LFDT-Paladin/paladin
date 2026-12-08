/*
 * Copyright contributors to Paladin, an LFDT project
 *
 * Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software distributed under the License is distributed on
 * an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations under the License.
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package transportmgr

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/LFDT-Paladin/paladin/common/go/pkg/log"
	"github.com/LFDT-Paladin/paladin/config/pkg/confutil"
	"github.com/LFDT-Paladin/paladin/config/pkg/pldconf"
	"github.com/LFDT-Paladin/paladin/core/internal/components"
	"github.com/LFDT-Paladin/paladin/core/pkg/persistence"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldapi"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/query"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/retry"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func mockGetStateRetryThenOk(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
	mc.stateManager.On("GetStatesByID", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, false).
		Return(nil, fmt.Errorf("pop")).Once()
	mockGetStateOk(mc, conf)
}

func mockGetStateOk(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
	mGS := mc.stateManager.On("GetStatesByID", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, false)
	mGS.Run(func(args mock.Arguments) {
		id := (args[4].([]pldtypes.HexBytes))[0]
		mGS.Return([]*pldapi.State{
			{
				StateBase: pldapi.StateBase{
					DomainName:      args[2].(string),
					ContractAddress: args[3].(*pldtypes.EthAddress),
					ID:              id,
					Data:            []byte(fmt.Sprintf(`{"dataFor": "%s"}`, id.HexString())),
				},
			},
		}, nil)
	})
}

func TestReliableMessageResendRealDB(t *testing.T) {

	ctx, tm, tp, done := newTestTransport(t, true,
		mockGoodTransport,
		mockGetStateRetryThenOk,
		func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
			mc.registryManager.On("GetNodeTransports", mock.Anything, "node3").Return([]*components.RegistryNodeTransportEntry{
				{
					Node:      "node3",
					Transport: "test1",
				},
			}, nil)
		},
	)
	defer done()

	tm.sendShortRetry = retry.NewRetryLimited(&pldconf.RetryConfigWithMax{
		MaxAttempts: confutil.P(1),
	})
	tm.reliableScanRetry = retry.NewRetryIndefinite(&pldconf.RetryConfig{
		MaxDelay: confutil.P("1ms"),
	})
	tm.quiesceTimeout = 10 * time.Millisecond
	tm.reliableMessageResend = 10 * time.Millisecond
	tm.peerInactivityTimeout = 1 * time.Second
	tm.reliableMessagePageSize = 1 // forking pagination

	mockActivateDeactivateOk(tp)

	sentMessagesNode2 := make(chan *prototk.PaladinMsg)
	sentMessagesNode3 := make(chan *prototk.PaladinMsg)
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		sent := req.Message
		if req.Node == "node2" {
			sentMessagesNode2 <- sent
		} else {
			sentMessagesNode3 <- sent
		}
		return nil, nil
	}

	sds := make([]*components.StateDistribution, 4)
	for i := range sds {
		sds[i] = &components.StateDistribution{
			Domain:          "domain1",
			ContractAddress: pldtypes.RandAddress().String(),
			SchemaID:        pldtypes.RandHex(32),
			StateID:         pldtypes.RandHex(32),
		}
	}

	_ = tm.persistence.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		for i := range sds {
			var node string
			if i%2 == 0 {
				node = "node2"
			} else {
				node = "node3"
			}
			err := tm.SendReliable(ctx, dbTX, &pldapi.ReliableMessage{
				MessageType: pldapi.RMTState.Enum(),
				Node:        node,
				Metadata:    pldtypes.JSONString(sds[i]),
			})
			require.NoError(t, err)
		}
		return nil
	})

	// Build lookup maps for each node's expected state distributions.
	// The fullScan is paginated and DB query latency can push a later message past the
	// reliableMessageResend eligibility threshold before an earlier one, so messages may
	// arrive out of order within a node. Verify by StateID lookup rather than by index.
	node2Expected := make(map[string]*components.StateDistribution)
	node3Expected := make(map[string]*components.StateDistribution)
	for iSD, sd := range sds {
		if iSD%2 == 0 {
			node2Expected[sd.StateID] = sd
		} else {
			node3Expected[sd.StateID] = sd
		}
	}

	// Check each peer dispatches two messages twice (with the send retry kicking in)
	for range 2 {
		for iSD := range sds {
			var msg *prototk.PaladinMsg
			var expected map[string]*components.StateDistribution
			if iSD%2 == 0 {
				msg = <-sentMessagesNode2
				expected = node2Expected
			} else {
				msg = <-sentMessagesNode3
				expected = node3Expected
			}
			var receivedSD components.StateDistributionWithData
			err := json.Unmarshal(msg.Payload, &receivedSD)
			require.NoError(t, err)
			expectedSD, ok := expected[receivedSD.StateID]
			require.True(t, ok, "received unexpected StateID %s", receivedSD.StateID)
			require.Equal(t, expectedSD, &receivedSD.StateDistribution)
			var receivedState pldapi.State
			err = json.Unmarshal(receivedSD.StateData, &receivedState)
			require.NoError(t, err)
			require.JSONEq(t, fmt.Sprintf(`{"dataFor": "%s"}`, receivedSD.StateID), string(receivedSD.StateData))
		}
	}

	// From this point on we just drain, each peer separately as either can still be resending while the other closes
	go func() {
		for range sentMessagesNode2 {
		}
	}()
	go func() {
		for range sentMessagesNode3 {
		}
	}()

	// Close the peer
	tm.peers["node2"].close()
	tm.peers["node3"].close()

	// Clean up the routine
	close(sentMessagesNode2)
	close(sentMessagesNode3)

}

func TestFireAndForgetSendNotBlockedByReliableSendRealDB(t *testing.T) {
	ctx, tm, tp, done := newTestTransport(t, true,
		mockGoodTransport,
		mockGetStateOk,
	)
	defer done()

	mockActivateDeactivateOk(tp)
	reliableSending := make(chan struct{})
	releaseReliable := make(chan struct{})
	fireAndForgetSent := make(chan *prototk.PaladinMsg, 1)
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		if req.Message.MessageType == RMHMessageTypeStateDistribution {
			close(reliableSending)
			<-releaseReliable
		} else {
			fireAndForgetSent <- req.Message
		}
		return nil, nil
	}

	err := tm.persistence.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		return tm.SendReliable(ctx, dbTX, &pldapi.ReliableMessage{
			MessageType: pldapi.RMTState.Enum(),
			Node:        "node2",
			Metadata: pldtypes.JSONString(&components.StateDistribution{
				Domain:          "domain1",
				ContractAddress: pldtypes.RandAddress().String(),
				SchemaID:        pldtypes.RandHex(32),
				StateID:         pldtypes.RandHex(32),
			}),
		})
	})
	require.NoError(t, err)
	<-reliableSending

	message := testMessage()
	require.NoError(t, tm.Send(ctx, message))
	sent := <-fireAndForgetSent
	assert.Equal(t, message.CorrelationID.String(), *sent.CorrelationId)

	close(releaseReliable)
}

func TestReliableMessageSendSendQuiesceRealDB(t *testing.T) {

	ctx, tm, tp, done := newTestTransport(t, true,
		func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
			conf.PeerReaperInterval = confutil.P("500ms")
		},
		mockGoodTransport,
		mockGetStateOk,
	)
	defer done()

	log.SetLevel("debug")

	tm.sendShortRetry = retry.NewRetryLimited(&pldconf.RetryConfigWithMax{
		MaxAttempts: confutil.P(1),
	})
	tm.quiesceTimeout = 10 * time.Millisecond
	tm.reliableMessageResend = 1 * time.Second
	tm.peerInactivityTimeout = 100 * time.Millisecond

	mockActivateDeactivateOk(tp)

	sentMessages := make(chan *prototk.PaladinMsg)
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		sent := req.Message
		sentMessages <- sent
		return nil, nil
	}

	// Here we send two messages one at a time and check they arrive
	msgIDs := make([]uuid.UUID, 2)
	for i := 0; i < 2; i++ {
		sd := &components.StateDistribution{
			Domain:          "domain1",
			ContractAddress: pldtypes.RandAddress().String(),
			SchemaID:        pldtypes.RandHex(32),
			StateID:         pldtypes.RandHex(32),
		}

		err := tm.persistence.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
			return tm.SendReliable(ctx, dbTX, &pldapi.ReliableMessage{
				MessageType: pldapi.RMTState.Enum(),
				Node:        "node2",
				Metadata:    pldtypes.JSONString(sd),
			})
		})
		require.NoError(t, err)

		msg := <-sentMessages
		var receivedSD components.StateDistributionWithData
		err = json.Unmarshal(msg.Payload, &receivedSD)
		require.NoError(t, err)
		require.Equal(t, sd, &receivedSD.StateDistribution)
		var receivedState pldapi.State
		err = json.Unmarshal(receivedSD.StateData, &receivedState)
		require.NoError(t, err)
		require.JSONEq(t, fmt.Sprintf(`{"dataFor": "%s"}`, receivedSD.StateID), string(receivedSD.StateData))

		msgIDs[i] = uuid.MustParse(msg.MessageId)
	}

	// Deliver the two acks
	p := tm.peers["node2"]
	for _, msgID := range msgIDs {
		rmr, err := tp.t.ReceiveMessage(ctx, &prototk.ReceiveMessageRequest{
			FromNode: "node2",
			Message:  buildAck(msgID, ""),
		})
		require.NoError(t, err)
		assert.NotNil(t, rmr)
	}

	// Wait for the peer to end via quiesce
	<-p.senderDone

}

func TestSendBadReliableMessageMarkedFailRealDB(t *testing.T) {

	ctx, tm, tp, done := newTestTransport(t, true,
		mockGoodTransport,
		func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
			// missing state
			mc.stateManager.On("GetStatesByID", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, false).
				Return(nil, nil).Once()
		},
	)
	defer done()

	tm.sendShortRetry = retry.NewRetryLimited(&pldconf.RetryConfigWithMax{
		MaxAttempts: confutil.P(1),
	})
	tm.quiesceTimeout = 10 * time.Millisecond
	tm.reliableMessageResend = 10 * time.Millisecond
	tm.peerInactivityTimeout = 1 * time.Second

	mockActivateDeactivateOk(tp)

	// First with missing metadata
	rm := &pldapi.ReliableMessage{
		MessageType: pldapi.RMTState.Enum(),
		Node:        "node2",
	}
	err := tm.persistence.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		return tm.SendReliable(ctx, dbTX, rm)
	})
	require.NoError(t, err)

	// Second with missing state
	rm2 := &pldapi.ReliableMessage{
		MessageType: pldapi.RMTState.Enum(),
		Node:        "node2",
		Metadata: pldtypes.JSONString(&components.StateDistribution{
			Domain:          "domain1",
			ContractAddress: pldtypes.RandAddress().String(),
			SchemaID:        pldtypes.RandHex(32),
			StateID:         pldtypes.RandHex(32),
		}),
	}
	err = tm.persistence.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		return tm.SendReliable(ctx, dbTX, rm2)
	})
	require.NoError(t, err)

	// Wait for nack
	var rmWithAck *pldapi.ReliableMessage
	for (rmWithAck == nil || rmWithAck.Ack == nil) && !t.Failed() {
		time.Sleep(10 * time.Millisecond)
		rmWithAck, err = tm.getReliableMessageByID(ctx, tm.persistence.NOTX(), rm.ID)
		require.NoError(t, err)
	}
	require.NotNil(t, rmWithAck.Ack)
	require.Regexp(t, "PD012016", rmWithAck.Ack.Error)

	// Second nack
	var rm2WithAck *pldapi.ReliableMessage
	for (rm2WithAck == nil || rm2WithAck.Ack == nil) && !t.Failed() {
		time.Sleep(10 * time.Millisecond)
		rm2WithAck, err = tm.getReliableMessageByID(ctx, tm.persistence.NOTX(), rm2.ID)
		require.NoError(t, err)
	}
	require.NoError(t, err)
	require.NotNil(t, rm2WithAck.Ack)
	require.Regexp(t, "PD012014", rm2WithAck.Ack.Error)

}

func TestNameSortedPeers(t *testing.T) {

	peerList := nameSortedPeers{
		{PeerInfo: pldapi.PeerInfo{Name: "ccc"}},
		{PeerInfo: pldapi.PeerInfo{Name: "aaa"}},
		{PeerInfo: pldapi.PeerInfo{Name: "ddd"}},
		{PeerInfo: pldapi.PeerInfo{Name: "bbb"}},
	}

	sort.Sort(peerList)

	require.Equal(t, nameSortedPeers{
		{PeerInfo: pldapi.PeerInfo{Name: "aaa"}},
		{PeerInfo: pldapi.PeerInfo{Name: "bbb"}},
		{PeerInfo: pldapi.PeerInfo{Name: "ccc"}},
		{PeerInfo: pldapi.PeerInfo{Name: "ddd"}},
	}, peerList)

}

func TestQueryPeers(t *testing.T) {
	ctx := context.Background()
	tm := &transportManager{
		peers: map[string]*peer{
			"node1": {PeerInfo: pldapi.PeerInfo{Name: "node1"}},
			"node2": {PeerInfo: pldapi.PeerInfo{Name: "node2"}},
			"node3": {PeerInfo: pldapi.PeerInfo{Name: "node3"}},
		},
	}

	peers, err := tm.queryPeers(ctx, query.NewQueryBuilder().
		In("name", []any{"node1", "node3"}).
		Limit(10).
		Query())
	require.NoError(t, err)
	require.Len(t, peers, 2)
	require.Equal(t, "node1", peers[0].Name)
	require.Equal(t, "node3", peers[1].Name)

	peers, err = tm.queryPeers(ctx, query.NewQueryBuilder().
		Equal("name", "node2").
		Limit(10).
		Query())
	require.NoError(t, err)
	require.Len(t, peers, 1)
	require.Equal(t, "node2", peers[0].Name)

	peers, err = tm.queryPeers(ctx, query.NewQueryBuilder().Limit(1).Query())
	require.NoError(t, err)
	require.Len(t, peers, 1)
	require.Equal(t, "node1", peers[0].Name)

	peers, err = tm.queryPeers(ctx, query.NewQueryBuilder().Sort("-name").Limit(10).Query())
	require.NoError(t, err)
	require.Len(t, peers, 3)
	require.Equal(t, "node3", peers[0].Name)
	require.Equal(t, "node2", peers[1].Name)
	require.Equal(t, "node1", peers[2].Name)

	_, err = tm.queryPeers(ctx, query.NewQueryBuilder().Equal("wrong", "node1").Limit(1).Query())
	require.Regexp(t, "PD010700.*wrong", err)

	_, err = tm.queryPeers(ctx, query.NewQueryBuilder().Limit(1).Sort("wrong").Query())
	require.Regexp(t, "PD010700.*wrong", err)

	_, err = tm.queryPeers(ctx, query.NewQueryBuilder().Query())
	require.Regexp(t, "PD010721", err)
}

func TestQueryPeersSortErrorNoPeers(t *testing.T) {
	// With no active peers the per-peer EvalQuery loop never runs, so an invalid sort field is not
	// caught during matching — it must instead surface from SortValueSetInPlace.
	ctx := context.Background()
	tm := &transportManager{peers: map[string]*peer{}}

	_, err := tm.queryPeers(ctx, query.NewQueryBuilder().Limit(1).Sort("wrong").Query())
	require.Regexp(t, "PD010700.*wrong", err)
}

func TestConnectionRace(t *testing.T) {

	connWaiting := make(chan struct{})
	connRelease := make(chan struct{})

	ctx, tm, tp, done := newTestTransport(t, false,
		func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
			mGNT := mc.registryManager.On("GetNodeTransports", mock.Anything, "node2").Return([]*components.RegistryNodeTransportEntry{
				{
					Node:      "node2",
					Transport: "test1",
					Details:   `{"likely":"json stuff"}`,
				},
			}, nil)
			mGNT.Run(func(args mock.Arguments) {
				close(connWaiting)
				<-connRelease
			})
		},
	)
	defer done()

	mockActivateDeactivateOk(tp)
	connDone := make(chan bool)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := tm.connectPeer(ctx, "node2", true)
			require.NoError(t, err)
			connDone <- true
		}()
	}
	<-connWaiting
	time.Sleep(10 * time.Millisecond)
	close(connRelease)
	<-connDone
	<-connDone

}

func TestActivateFail(t *testing.T) {

	ctx, tm, tp, done := newTestTransport(t, false, mockGoodTransport)
	defer done()

	tp.Functions.ActivatePeer = func(ctx context.Context, anr *prototk.ActivatePeerRequest) (*prototk.ActivatePeerResponse, error) {
		return nil, fmt.Errorf("pop")
	}

	_, err := tm.getPeer(ctx, "node2", true)
	assert.Regexp(t, "pop", err)

}

func TestActivateBadPeerInfo(t *testing.T) {

	ctx, tm, tp, done := newTestTransport(t, false, mockGoodTransport)
	defer done()

	tp.Functions.ActivatePeer = func(ctx context.Context, anr *prototk.ActivatePeerRequest) (*prototk.ActivatePeerResponse, error) {
		return &prototk.ActivatePeerResponse{PeerInfoJson: "!{ not valid JSON"}, nil
	}

	p, err := tm.getPeer(ctx, "node2", true)
	assert.NoError(t, err)
	assert.Regexp(t, "!{ not valid JSON", p.Outbound["info"])

}

func TestDeactivateFail(t *testing.T) {

	ctx, tm, tp, done := newTestTransport(t, false,
		mockGoodTransport,
		mockEmptyReliableMsgs,
	)
	defer done()

	tm.reliableMessageResend = 1 * time.Second
	tm.peerInactivityTimeout = 1 * time.Second
	tm.quiesceTimeout = 1 * time.Millisecond

	tp.Functions.ActivatePeer = func(ctx context.Context, anr *prototk.ActivatePeerRequest) (*prototk.ActivatePeerResponse, error) {
		return &prototk.ActivatePeerResponse{PeerInfoJson: `{"endpoint":"some.url"}`}, nil
	}
	tp.Functions.DeactivatePeer = func(ctx context.Context, dnr *prototk.DeactivatePeerRequest) (*prototk.DeactivatePeerResponse, error) {
		return nil, fmt.Errorf("pop")
	}

	_, err := tm.getPeer(ctx, "node2", true)
	require.NoError(t, err)

}

func TestReapPeerDeactivateErrorWhileActivated(t *testing.T) {

	ctx, tm, tp, done := newTestTransport(t, false)
	defer done()

	var deactivateCalls atomic.Int32
	tp.Functions.DeactivatePeer = func(ctx context.Context, dnr *prototk.DeactivatePeerRequest) (*prototk.DeactivatePeerResponse, error) {
		deactivateCalls.Add(1)
		return nil, fmt.Errorf("deactivate error")
	}

	// The sender goroutine has already exited (senderDone closed, senderStarted false), but the
	// plugin was activated and never deactivated. reapPeer must still deactivate it.
	senderDone := make(chan struct{})
	close(senderDone)

	pCtx, pCancelCtx := context.WithCancel(ctx)
	p := &peer{
		ctx:                    pCtx,
		cancelCtx:              pCancelCtx,
		tm:                     tm,
		transport:              tp.t,
		senderDone:             senderDone,
		persistedMsgsAvailable: make(chan struct{}, 1),
		sendQueue:              make(chan *msgWithErrChan, 1),
		PeerInfo:               pldapi.PeerInfo{Name: "node2"},
		transportActivated:     true,
	}

	tm.peersLock.Lock()
	tm.peers["node2"] = p
	tm.peersLock.Unlock()

	// reapPeer must call DeactivatePeer, log the error, and clear the activated flag
	tm.reapPeer(p)
	require.Equal(t, int32(1), deactivateCalls.Load())
	require.False(t, p.transportActivated)

	// A second reap must not deactivate again
	tm.reapPeer(p)
	require.Equal(t, int32(1), deactivateCalls.Load())

}

func TestReapPeerReceiveOnlyNotDeactivated(t *testing.T) {

	ctx, tm, tp, done := newTestTransport(t, false)
	defer done()

	tp.Functions.DeactivatePeer = func(ctx context.Context, dnr *prototk.DeactivatePeerRequest) (*prototk.DeactivatePeerResponse, error) {
		require.Fail(t, "DeactivatePeer must not be called for a peer that was never activated")
		return nil, nil
	}

	// A receive-only peer never calls ActivatePeer on the plugin
	p, err := tm.getPeer(ctx, "node2", false)
	require.NoError(t, err)
	require.False(t, p.transportActivated)
	require.False(t, p.senderStarted.Load())

	tm.reapPeer(p)

}

func TestReapPeerAfterSenderStoppedDeactivates(t *testing.T) {
	ctx, tm, tp, done := newTestTransport(t, false,
		func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
			mc.db.Mock.ExpectQuery("SELECT.*reliable_msgs").WillReturnRows(sqlmock.NewRows([]string{}))
			mc.db.Mock.MatchExpectationsInOrder(false)
		},
		mockGoodTransport)
	defer done()

	tm.sendShortRetry = retry.NewRetryLimited(&pldconf.RetryConfigWithMax{
		MaxAttempts: confutil.P(1),
	})
	tm.sendFailureResetThreshold = 1

	tp.Functions.ActivatePeer = func(ctx context.Context, anr *prototk.ActivatePeerRequest) (*prototk.ActivatePeerResponse, error) {
		return &prototk.ActivatePeerResponse{PeerInfoJson: `{"endpoint":"some.url"}`}, nil
	}
	var deactivateCalls atomic.Int32
	tp.Functions.DeactivatePeer = func(ctx context.Context, dnr *prototk.DeactivatePeerRequest) (*prototk.DeactivatePeerResponse, error) {
		deactivateCalls.Add(1)
		return &prototk.DeactivatePeerResponse{}, nil
	}
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		return nil, fmt.Errorf("send failed")
	}

	// The send fails and stops the sender loop at threshold=1, leaving the plugin activated
	err := tm.Send(ctx, testMessage())
	require.NoError(t, err)

	// Send registers the peer and starts its sender before returning, so the peer is
	// in the map now, and the sender loop closes senderDone when it gives up
	p := tm.getActivePeer("node2")
	require.NotNil(t, p)
	<-p.senderDone

	// Reaping the peer with its sender already stopped must still tell the plugin
	tm.reapPeer(p)
	require.Equal(t, int32(1), deactivateCalls.Load())
}

func TestGetReliableMessageByIDFail(t *testing.T) {

	ctx, tm, _, done := newTestTransport(t, false, func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
		mc.db.Mock.ExpectQuery("SELECT.*reliable_msgs").WillReturnError(fmt.Errorf("pop"))
	})
	defer done()

	_, err := tm.getReliableMessageByID(ctx, tm.persistence.NOTX(), uuid.New())
	require.Regexp(t, "pop", err)

}

func TestGetReliableMessageScanNoAction(t *testing.T) {

	_, tm, _, done := newTestTransport(t, false)
	defer done()

	tm.reliableMessageResend = 100 * time.Second

	p := &peer{
		tm:           tm,
		lastFullScan: time.Now(),
	}

	require.Nil(t, p.reliableMessageScan(false))

}

func TestProcessReliableMsgPageFullScanIgnoreRecent(t *testing.T) {

	ctx, tm, _, done := newTestTransport(t, false)
	defer done()

	p := &peer{
		ctx: ctx,
		tm:  tm,
	}

	// A full scan (isTriggeredScan=false) should skip messages created less than reliableMessageResend ago.
	err := p.processReliableMsgPage(tm.persistence.NOTX(), []*pldapi.ReliableMessage{
		{
			ID:       uuid.New(),
			Sequence: 50,
			Created:  pldtypes.TimestampNow(),
		},
	}, false)
	require.NoError(t, err)

}

func TestProcessReliableMsgPageIgnoreUnsupported(t *testing.T) {

	ctx, tm, _, done := newTestTransport(t, false, func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
		mc.db.Mock.ExpectExec("INSERT.*reliable_msg_acks").WillReturnError(fmt.Errorf("pop"))
	})
	defer done()

	p := &peer{
		ctx: ctx,
		tm:  tm,
	}

	err := p.processReliableMsgPage(tm.persistence.NOTX(), []*pldapi.ReliableMessage{
		{
			ID:          uuid.New(),
			Sequence:    50,
			Created:     pldtypes.TimestampNow(),
			MessageType: pldtypes.Enum[pldapi.ReliableMessageType]("wrong"),
		},
	}, true)
	require.Regexp(t, "pop", err)

}

func TestProcessReliableMsgPageInsertFail(t *testing.T) {

	ctx, tm, tp, done := newTestTransport(t, false,
		mockGetStateOk,
		func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
			mc.db.Mock.ExpectExec("INSERT.*reliable_msgs").WillReturnResult(driver.ResultNoRows)
		})
	defer done()

	p := &peer{
		ctx:       ctx,
		tm:        tm,
		transport: tp.t,
	}

	sd := &components.StateDistribution{
		Domain:          "domain1",
		ContractAddress: pldtypes.RandAddress().String(),
		SchemaID:        pldtypes.RandHex(32),
		StateID:         pldtypes.RandHex(32),
	}

	rm := &pldapi.ReliableMessage{
		ID:          uuid.New(),
		Sequence:    50,
		MessageType: pldapi.RMTState.Enum(),
		Node:        "node2",
		Metadata:    pldtypes.JSONString(sd),
		Created:     pldtypes.TimestampNow(),
	}

	err := p.processReliableMsgPage(tm.persistence.NOTX(), []*pldapi.ReliableMessage{rm}, true)
	require.Regexp(t, "PD020302", err)

}

func TestProcessReliableMsgPagePrivacyGroup(t *testing.T) {

	schemaID := pldtypes.RandBytes32()
	ctx, tm, tp, done := newTestTransport(t, false,
		mockGetStateOk,
		func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
			mc.db.Mock.ExpectExec("INSERT.*reliable_msgs").WillReturnResult(driver.ResultNoRows)
		})
	defer done()

	p := &peer{
		ctx:       ctx,
		tm:        tm,
		transport: tp.t,
	}

	pgd := &components.PrivacyGroupDistribution{
		GenesisTransaction: uuid.New(),
		GenesisState: components.StateDistributionWithData{
			StateDistribution: components.StateDistribution{
				Domain:          "domain1",
				ContractAddress: pldtypes.RandAddress().String(),
				SchemaID:        schemaID.String(),
				StateID:         pldtypes.RandHex(32),
			},
		},
	}

	rm := &pldapi.ReliableMessage{
		ID:          uuid.New(),
		Sequence:    50,
		MessageType: pldapi.RMTPrivacyGroup.Enum(),
		Node:        "node2",
		Metadata:    pldtypes.JSONString(pgd),
		Created:     pldtypes.TimestampNow(),
	}

	sentMessages := make(chan *prototk.PaladinMsg, 1)
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		sent := req.Message
		sentMessages <- sent
		return nil, nil
	}

	err := p.processReliableMsgPage(tm.persistence.NOTX(), []*pldapi.ReliableMessage{rm}, true)
	require.NoError(t, err)

	sentMsg := <-sentMessages

	rMsg, err := parseReceivedMessage(ctx, "node2", sentMsg)
	require.NoError(t, err)
	require.Equal(t, RMHMessageTypePrivacyGroup, rMsg.MessageType)

	rpg, err := parsePrivacyGroupDistribution(ctx, rMsg.MessageID, rMsg.Payload, "node2")
	require.NoError(t, err)
	require.Equal(t, "domain1", rpg.domain)
	require.JSONEq(t, fmt.Sprintf(`{"dataFor": "%s"}`, rpg.genesisState.ID.HexString()), rpg.genesisState.Data.Pretty())
	require.Equal(t, pgd.GenesisTransaction, rpg.genesisTx)
	require.Equal(t, "node2", rpg.node)
}

func TestProcessReliableMsgPagePrivacyGroupMessage(t *testing.T) {

	origMsg := &pldapi.PrivacyGroupMessage{
		ID:   uuid.New(),
		Sent: pldtypes.TimestampNow(),
		PrivacyGroupMessageInput: pldapi.PrivacyGroupMessageInput{
			Domain: "domain1",
			Group:  pldtypes.RandBytes(32),
			Topic:  "topic1",
			Data:   pldtypes.JSONString("some data"),
		},
	}
	ctx, tm, tp, done := newTestTransport(t, false,
		func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
			mc.groupManager.On("GetMessageByID", mock.Anything, mock.Anything, origMsg.ID, false).
				Return(origMsg, nil)

			mc.db.Mock.ExpectExec("INSERT.*reliable_msgs").WillReturnResult(driver.ResultNoRows)
		})
	defer done()

	p := &peer{
		ctx:       ctx,
		tm:        tm,
		transport: tp.t,
	}

	pmd := &components.PrivacyGroupMessageDistribution{
		Domain: "domain1",
		Group:  pldtypes.RandBytes(32),
		ID:     origMsg.ID,
	}

	rm := &pldapi.ReliableMessage{
		ID:          origMsg.ID,
		Sequence:    50,
		MessageType: pldapi.RMTPrivacyGroupMessage.Enum(),
		Node:        "node2",
		Metadata:    pldtypes.JSONString(pmd),
		Created:     pldtypes.TimestampNow(),
	}

	sentMessages := make(chan *prototk.PaladinMsg, 1)
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		sent := req.Message
		sentMessages <- sent
		return nil, nil
	}

	err := p.processReliableMsgPage(tm.persistence.NOTX(), []*pldapi.ReliableMessage{rm}, true)
	require.NoError(t, err)

	sentMsg := <-sentMessages

	rMsg, err := parseReceivedMessage(ctx, "node2", sentMsg)
	require.NoError(t, err)
	require.Equal(t, RMHMessageTypePrivacyGroupMessage, rMsg.MessageType)

	receivedMsg, err := parsePrivacyGroupMessage(ctx, rMsg.FromNode, rMsg.MessageID, rMsg.Payload)
	require.NoError(t, err)
	origMsg.Received = receivedMsg.Received // expect to be changed on incoming message
	origMsg.Node = receivedMsg.Node         // expect to be changed on incoming message
	require.Equal(t, origMsg, receivedMsg)
}

func TestProcessReliableMsgPageReceipt(t *testing.T) {

	ctx, tm, tp, done := newTestTransport(t, false,
		func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
			mc.db.Mock.ExpectExec("INSERT.*reliable_msgs").WillReturnResult(driver.ResultNoRows)
		})
	defer done()

	p := &peer{
		ctx:       ctx,
		tm:        tm,
		transport: tp.t,
	}

	receipt := &components.ReceiptInput{
		Domain:        "domain1",
		ReceiptType:   components.RT_Success,
		TransactionID: uuid.New(),
	}

	rm := &pldapi.ReliableMessage{
		ID:          uuid.New(),
		Sequence:    50,
		MessageType: pldapi.RMTReceipt.Enum(),
		Node:        "node2",
		Metadata:    pldtypes.JSONString(receipt),
		Created:     pldtypes.TimestampNow(),
	}

	sentMessages := make(chan *prototk.PaladinMsg, 1)
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		sent := req.Message
		sentMessages <- sent
		return nil, nil
	}

	err := p.processReliableMsgPage(tm.persistence.NOTX(), []*pldapi.ReliableMessage{rm}, true)
	require.NoError(t, err)

	sentMsg := <-sentMessages

	rMsg, err := parseReceivedMessage(ctx, "node2", sentMsg)
	require.NoError(t, err)
	require.Equal(t, RMHMessageTypeReceipt, rMsg.MessageType)

	receivedReceipt, err := parseMessageReceiptDistribution(ctx, rMsg.MessageID, rMsg.Payload)
	require.NoError(t, err)
	require.Equal(t, "domain1", receivedReceipt.Domain)
	require.Equal(t, components.RT_Success, receivedReceipt.ReceiptType)
	require.Equal(t, receipt.TransactionID, receivedReceipt.TransactionID)
}

func TestSendMessageErrorHandlerCalled(t *testing.T) {
	ctx, tm, tp, done := newTestTransport(t, false,
		mockEmptyReliableMsgs,
		mockGoodTransport)
	defer done()

	tm.sendShortRetry = retry.NewRetryLimited(&pldconf.RetryConfigWithMax{
		MaxAttempts: confutil.P(1),
	})
	tm.reliableMessageResend = 1 * time.Second
	tm.peerInactivityTimeout = 1 * time.Second

	mockActivateDeactivateOk(tp)

	// Configure SendMessage to return an error
	sendError := fmt.Errorf("send failed")
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		return nil, sendError
	}

	// Set up error handler that captures the context and error
	var capturedCtx context.Context
	var capturedErr error
	errorHandlerCalled := make(chan struct{})
	errorHandler := func(ctx context.Context, err error) {
		capturedCtx = ctx
		capturedErr = err
		close(errorHandlerCalled)
	}

	// Send message with error handler
	message := testMessage()
	err := tm.Send(ctx, message, &components.TransportSendOptions{
		ErrorHandler: errorHandler,
	})
	require.NoError(t, err) // Send itself should succeed (queuing)

	// Wait for error handler to be called
	select {
	case <-errorHandlerCalled:
		// Error handler was called
	case <-time.After(100 * time.Millisecond):
		t.Fatal("error handler was not called within timeout")
	}

	// Verify error handler was called with correct context and error
	require.NotNil(t, capturedCtx)
	require.Equal(t, sendError, capturedErr)

	// Clean up
	p := tm.peers["node2"]
	if p != nil {
		p.close()
	}
}

func TestSendConsecutiveFailureThresholdRestartsSenderAndReconnects(t *testing.T) {
	ctx, tm, tp, done := newTestTransport(t, false,
		func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
			// One full reliable-message scan happens at sender startup.
			// This test intentionally restarts sender once after one send failure.
			for range 4 {
				mc.db.Mock.ExpectQuery("SELECT.*reliable_msgs").WillReturnRows(sqlmock.NewRows([]string{}))
			}
			mc.db.Mock.MatchExpectationsInOrder(false)
		},
		mockGoodTransport)
	defer done()

	tm.sendShortRetry = retry.NewRetryLimited(&pldconf.RetryConfigWithMax{
		MaxAttempts: confutil.P(1),
	})
	tm.reliableMessageResend = 1 * time.Second
	tm.peerInactivityTimeout = 1 * time.Second
	tm.sendFailureResetThreshold = 1

	var activateCalls atomic.Int32
	tp.Functions.ActivatePeer = func(ctx context.Context, anr *prototk.ActivatePeerRequest) (*prototk.ActivatePeerResponse, error) {
		activateCalls.Add(1)
		return &prototk.ActivatePeerResponse{PeerInfoJson: `{"endpoint":"some.url"}`}, nil
	}
	tp.Functions.DeactivatePeer = func(ctx context.Context, dnr *prototk.DeactivatePeerRequest) (*prototk.DeactivatePeerResponse, error) {
		return &prototk.DeactivatePeerResponse{}, nil
	}

	var sendCalls atomic.Int32
	secondSendSucceeded := make(chan struct{}, 1)
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		call := sendCalls.Add(1)
		if call == 1 {
			return nil, fmt.Errorf("PD030016: Send for node that is not active '%s'", req.Node)
		}
		select {
		case secondSendSucceeded <- struct{}{}:
		default:
		}
		return &prototk.SendMessageResponse{}, nil
	}

	// First send fails and should stop the current sender loop at threshold=1.
	err := tm.Send(ctx, testMessage())
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		p := tm.peers["node2"]
		return p != nil && !p.senderStarted.Load()
	}, 2*time.Second, 10*time.Millisecond)

	// Second send should trigger re-activation and succeed.
	err = tm.Send(ctx, testMessage())
	require.NoError(t, err)

	<-secondSendSucceeded
	require.GreaterOrEqual(t, activateCalls.Load(), int32(2))
}

func TestFireAndForgetFailureThresholdStopsRetryingReliableScan(t *testing.T) {
	ctx, tm, tp, done := newTestTransport(t, false, mockGoodTransport)
	defer done()

	tm.sendShortRetry = retry.NewRetryLimited(&pldconf.RetryConfigWithMax{
		MaxAttempts: confutil.P(1),
	})
	// The reliable scan fails on the unmocked DB, and waits an hour before each retry.
	tm.reliableScanRetry = retry.NewRetryIndefinite(&pldconf.RetryConfig{
		InitialDelay: confutil.P("1h"),
	})
	tm.sendFailureResetThreshold = 1

	mockActivateDeactivateOk(tp)
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		return nil, fmt.Errorf("send failed")
	}

	require.NoError(t, tm.Send(ctx, testMessage()))

	<-tm.getActivePeer("node2").senderDone
}

func TestReliableScanConsecutiveFailureThresholdStopsSender(t *testing.T) {
	ctx, tm, tp, done := newTestTransport(t, true,
		mockGoodTransport,
		mockGetStateOk,
	)
	defer done()

	tm.sendShortRetry = retry.NewRetryLimited(&pldconf.RetryConfigWithMax{
		MaxAttempts: confutil.P(1),
	})
	tm.sendFailureResetThreshold = 1
	tm.reliableMessageResend = 1 * time.Second
	tm.peerInactivityTimeout = 1 * time.Second

	mockActivateDeactivateOk(tp)

	sendAttempted := make(chan struct{}, 1)
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		select {
		case sendAttempted <- struct{}{}:
		default:
		}
		return nil, fmt.Errorf("send failed")
	}

	sd := &components.StateDistribution{
		Domain:          "domain1",
		ContractAddress: pldtypes.RandAddress().String(),
		SchemaID:        pldtypes.RandHex(32),
		StateID:         pldtypes.RandHex(32),
	}

	err := tm.persistence.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		return tm.SendReliable(ctx, dbTX, &pldapi.ReliableMessage{
			MessageType: pldapi.RMTState.Enum(),
			Node:        "node2",
			Metadata:    pldtypes.JSONString(sd),
		})
	})
	require.NoError(t, err)

	<-sendAttempted
	require.Eventually(t, func() bool {
		p := tm.peers["node2"]
		return p != nil && !p.senderStarted.Load()
	}, 2*time.Second, 10*time.Millisecond)
}

func TestProcessReliableMsgPagePublicTransactionSubmission(t *testing.T) {

	ctx, tm, tp, done := newTestTransport(t, false,
		func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
			mc.db.Mock.ExpectExec("INSERT.*reliable_msgs").WillReturnResult(driver.ResultNoRows)
		})
	defer done()

	p := &peer{
		ctx:       ctx,
		tm:        tm,
		transport: tp.t,
	}

	publicTxSubmission := &pldapi.PublicTxWithBinding{
		PublicTx: &pldapi.PublicTx{
			From:  *pldtypes.RandAddress(),
			To:    pldtypes.RandAddress(),
			Data:  pldtypes.HexBytes(pldtypes.RandBytes(100)),
			Nonce: confutil.P(pldtypes.HexUint64(2)),
		},
		PublicTxBinding: pldapi.PublicTxBinding{
			Transaction:                uuid.New(),
			TransactionType:            pldapi.TransactionTypePublic.Enum(),
			TransactionSender:          "node2",
			TransactionContractAddress: "contractAddress",
		},
	}

	rm := &pldapi.ReliableMessage{
		ID:          uuid.New(),
		Sequence:    50,
		MessageType: pldapi.RMTPublicTransactionSubmission.Enum(),
		Node:        "node2",
		Metadata:    pldtypes.JSONString(publicTxSubmission),
		Created:     pldtypes.TimestampNow(),
	}

	sentMessages := make(chan *prototk.PaladinMsg, 1)
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		sent := req.Message
		sentMessages <- sent
		return nil, nil
	}

	err := p.processReliableMsgPage(tm.persistence.NOTX(), []*pldapi.ReliableMessage{rm}, true)
	require.NoError(t, err)

	sentMsg := <-sentMessages

	rMsg, err := parseReceivedMessage(ctx, "node2", sentMsg)
	require.NoError(t, err)
	require.Equal(t, RMHMessageTypePublicTransactionSubmission, rMsg.MessageType)

	var receivedPublicTxSubmission pldapi.PublicTxWithBinding
	err = json.Unmarshal(rMsg.Payload, &receivedPublicTxSubmission)
	require.NoError(t, err)
	require.Equal(t, publicTxSubmission.From, receivedPublicTxSubmission.From)
	require.Equal(t, publicTxSubmission.To, receivedPublicTxSubmission.To)
	require.Equal(t, publicTxSubmission.Data, receivedPublicTxSubmission.Data)
	require.Equal(t, publicTxSubmission.Nonce, receivedPublicTxSubmission.Nonce)
	require.Equal(t, publicTxSubmission.Transaction, receivedPublicTxSubmission.Transaction)
	require.Equal(t, publicTxSubmission.TransactionType, receivedPublicTxSubmission.TransactionType)
	require.Equal(t, publicTxSubmission.TransactionSender, receivedPublicTxSubmission.TransactionSender)
	require.Equal(t, publicTxSubmission.TransactionContractAddress, receivedPublicTxSubmission.TransactionContractAddress)
}

func TestProcessReliableMsgPageSequencingActivity(t *testing.T) {

	ctx, tm, tp, done := newTestTransport(t, false,
		func(mc *mockComponents, conf *pldconf.TransportManagerInlineConfig) {
			mc.db.Mock.ExpectExec("INSERT.*reliable_msgs").WillReturnResult(driver.ResultNoRows)
		})
	defer done()

	p := &peer{
		ctx:       ctx,
		tm:        tm,
		transport: tp.t,
	}

	sequencerActivity := &components.SequencingActivity{
		SubjectID:      "subjectID",
		Timestamp:      pldtypes.TimestampNow(),
		ActivityType:   string(pldapi.SequencerActivityType_Dispatch),
		SequencingNode: "node2",
		TransactionID:  uuid.New(),
	}

	rm := &pldapi.ReliableMessage{
		ID:          uuid.New(),
		Sequence:    50,
		MessageType: pldapi.RMTSequencingActivity.Enum(),
		Node:        "node2",
		Metadata:    pldtypes.JSONString(sequencerActivity),
		Created:     pldtypes.TimestampNow(),
	}

	sentMessages := make(chan *prototk.PaladinMsg, 1)
	tp.Functions.SendMessage = func(ctx context.Context, req *prototk.SendMessageRequest) (*prototk.SendMessageResponse, error) {
		sent := req.Message
		sentMessages <- sent
		return nil, nil
	}

	err := p.processReliableMsgPage(tm.persistence.NOTX(), []*pldapi.ReliableMessage{rm}, true)
	require.NoError(t, err)

	sentMsg := <-sentMessages

	rMsg, err := parseReceivedMessage(ctx, "node2", sentMsg)
	require.NoError(t, err)
	require.Equal(t, RMHMessageTypeSequencingActivity, rMsg.MessageType)

	var receivedSequencerActivity components.SequencingActivity
	err = json.Unmarshal(rMsg.Payload, &receivedSequencerActivity)
	require.NoError(t, err)
	require.Equal(t, sequencerActivity.SubjectID, receivedSequencerActivity.SubjectID)
	require.Equal(t, sequencerActivity.Timestamp, receivedSequencerActivity.Timestamp)
	require.Equal(t, sequencerActivity.ActivityType, receivedSequencerActivity.ActivityType)
	require.Equal(t, sequencerActivity.SequencingNode, receivedSequencerActivity.SequencingNode)
	require.Equal(t, sequencerActivity.TransactionID, receivedSequencerActivity.TransactionID)
}

func TestIsInactiveNewPeerNotReapedBeforeTimeout(t *testing.T) {

	_, tm, _, done := newTestTransport(t, false)
	defer done()

	// set sufficently high that it will never be exceeded by this test
	tm.peerInactivityTimeout = 1 * time.Hour

	now := pldtypes.TimestampNow()
	p := &peer{
		tm: tm,
		PeerInfo: pldapi.PeerInfo{
			Stats: pldapi.PeerStats{
				CreatedAt: &now,
			},
		},
	}

	assert.False(t, p.isInactive(), "newly created peer must not be considered inactive")
}

func TestIsInactiveOldPeerReapedWithNoActivity(t *testing.T) {

	_, tm, _, done := newTestTransport(t, false)
	defer done()

	tm.peerInactivityTimeout = 5 * time.Millisecond

	past := pldtypes.Timestamp(time.Now().Add(-10 * time.Millisecond).UnixNano())
	p := &peer{
		tm: tm,
		PeerInfo: pldapi.PeerInfo{
			Stats: pldapi.PeerStats{
				CreatedAt: &past,
			},
		},
	}

	assert.True(t, p.isInactive(), "peer older than timeout with no send/receive should be inactive")
}
