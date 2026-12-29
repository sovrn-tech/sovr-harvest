package chain

import (
	"context"
	"errors"
	"net"
	"reflect"
	"testing"
	"time"

	"cosmossdk.io/math"
	cmtservice "github.com/cosmos/cosmos-sdk/client/grpc/cmtservice"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	vestingtypes "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// fakeNode starts an in-memory gRPC server with the same codec as a node.
// register adds services to the server. fakeNode returns a Client that is
// connected to the server.
func fakeNode(t *testing.T, register func(*grpc.Server)) *Client {
	t.Helper()
	ln := bufconn.Listen(1 << 20)
	c, err := Dial("passthrough:///bufnet", true, grpc.WithContextDialer(
		func(ctx context.Context, _ string) (net.Conn, error) { return ln.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	srv := grpc.NewServer(grpc.ForceServerCodec(protoNamedCodec{c.cdc.(*codec.ProtoCodec).GRPCCodec()}))
	register(srv)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Stop)
	return c
}

// authServer implements only AccountInfo. It does not implement Account.
// Thus, the test fails if the client decodes concrete account types again.
type authServer struct {
	authtypes.UnimplementedQueryServer
	info *authtypes.BaseAccount
}

func (s authServer) AccountInfo(context.Context, *authtypes.QueryAccountInfoRequest) (*authtypes.QueryAccountInfoResponse, error) {
	return &authtypes.QueryAccountInfoResponse{Info: s.info}, nil
}

// legacyAuthServer implements only Account, as a node before SDK v0.47 or
// a gateway without AccountInfo does.
type legacyAuthServer struct {
	authtypes.UnimplementedQueryServer
	acc sdk.AccountI
}

func (s legacyAuthServer) Account(context.Context, *authtypes.QueryAccountRequest) (*authtypes.QueryAccountResponse, error) {
	anyAcc, err := codectypes.NewAnyWithValue(s.acc)
	if err != nil {
		return nil, err
	}
	return &authtypes.QueryAccountResponse{Account: anyAcc}, nil
}

type bankServer struct {
	banktypes.UnimplementedQueryServer
	empty bool
}

func (s bankServer) SpendableBalanceByDenom(_ context.Context, r *banktypes.QuerySpendableBalanceByDenomRequest) (*banktypes.QuerySpendableBalanceByDenomResponse, error) {
	if s.empty {
		return &banktypes.QuerySpendableBalanceByDenomResponse{}, nil
	}
	c := sdk.NewInt64Coin(r.Denom, 7_000_000)
	return &banktypes.QuerySpendableBalanceByDenomResponse{Balance: &c}, nil
}

// TestAccountUsesAccountInfo reads an account over the network. It checks
// that the pubkey is correct after the decode.
func TestAccountUsesAccountInfo(t *testing.T) {
	for name, withPub := range map[string]bool{"pubkey": true, "never signed": false} {
		t.Run(name, func(t *testing.T) {
			pub := secp256k1.GenPrivKey().PubKey()
			addr := sdk.AccAddress(pub.Address())
			info := &authtypes.BaseAccount{Address: addr.String(), AccountNumber: 186, Sequence: 3}
			if withPub {
				anyPub, err := codectypes.NewAnyWithValue(pub)
				if err != nil {
					t.Fatal(err)
				}
				info.PubKey = anyPub
			}
			c := fakeNode(t, func(srv *grpc.Server) {
				authtypes.RegisterQueryServer(srv, &authServer{info: info})
				banktypes.RegisterQueryServer(srv, &bankServer{})
			})

			a, err := c.account(context.Background(), addr, "usovr")
			if err != nil {
				t.Fatal(err)
			}
			if a.AccountNumber != 186 || a.Sequence != 3 || !a.Balance.Equal(math.NewInt(7_000_000)) {
				t.Fatalf("account = %+v", a)
			}
			switch {
			case withPub && (a.PubKey == nil || !a.PubKey.Equals(pub)):
				t.Fatalf("pubkey = %v, want %v", a.PubKey, pub)
			case !withPub && a.PubKey != nil:
				t.Fatalf("pubkey = %v, want nil", a.PubKey)
			}
		})
	}
}

// TestAccountFallsBackToAccount reads a vesting account from a node without
// AccountInfo.
func TestAccountFallsBackToAccount(t *testing.T) {
	pub := secp256k1.GenPrivKey().PubKey()
	addr := sdk.AccAddress(pub.Address())
	base := authtypes.NewBaseAccount(addr, pub, 186, 3)
	acc, err := vestingtypes.NewContinuousVestingAccount(base, sdk.NewCoins(sdk.NewInt64Coin("usovr", 1)), 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	c := fakeNode(t, func(srv *grpc.Server) {
		authtypes.RegisterQueryServer(srv, &legacyAuthServer{acc: acc})
		banktypes.RegisterQueryServer(srv, &bankServer{})
	})
	a, err := c.account(context.Background(), addr, "usovr")
	if err != nil {
		t.Fatal(err)
	}
	if a.AccountNumber != 186 || a.Sequence != 3 || a.PubKey == nil || !a.PubKey.Equals(pub) {
		t.Fatalf("account = %+v", a)
	}
}

// emptyTxServer answers every call with an empty response, as a broken or
// hostile node can do.
type emptyTxServer struct {
	txtypes.UnimplementedServiceServer
}

func (emptyTxServer) Simulate(context.Context, *txtypes.SimulateRequest) (*txtypes.SimulateResponse, error) {
	return &txtypes.SimulateResponse{}, nil
}
func (emptyTxServer) BroadcastTx(context.Context, *txtypes.BroadcastTxRequest) (*txtypes.BroadcastTxResponse, error) {
	return &txtypes.BroadcastTxResponse{}, nil
}

// TestEmptyResponsesAreErrors checks that empty node responses return errors,
// and do not cause a panic on a nil field.
func TestEmptyResponsesAreErrors(t *testing.T) {
	addr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	c := fakeNode(t, func(srv *grpc.Server) {
		authtypes.RegisterQueryServer(srv, &authServer{})
		banktypes.RegisterQueryServer(srv, &bankServer{empty: true})
		txtypes.RegisterServiceServer(srv, &emptyTxServer{})
	})
	ctx := context.Background()
	if _, err := c.account(ctx, addr, "usovr"); err == nil {
		t.Error("account: expected error for missing info")
	}
	info := &authtypes.BaseAccount{Address: addr.String()}
	c2 := fakeNode(t, func(srv *grpc.Server) {
		authtypes.RegisterQueryServer(srv, &authServer{info: info})
		banktypes.RegisterQueryServer(srv, &bankServer{empty: true})
	})
	if _, err := c2.account(ctx, addr, "usovr"); err == nil {
		t.Error("account: expected error for missing balance")
	}
	tx := Tx{GasLimit: 1, Fee: sdk.NewCoins(sdk.NewInt64Coin("usovr", 1))}
	if _, err := c.Simulate(ctx, tx, &secp256k1.PubKey{}, 0); err == nil {
		t.Error("simulate: expected error for missing gas info")
	}
	if _, err := c.Broadcast(ctx, []byte("tx")); err == nil {
		t.Error("broadcast: expected error for missing tx response")
	}
}

type authzServer struct {
	authz.UnimplementedQueryServer
	grants []authz.Authorization
	// nextKey makes each page report a next page. A hostile node can use it to
	// make the client read pages forever.
	nextKey []byte
}

func (s authzServer) Grants(context.Context, *authz.QueryGrantsRequest) (*authz.QueryGrantsResponse, error) {
	res := &authz.QueryGrantsResponse{}
	for _, a := range s.grants {
		anyAuth, err := codectypes.NewAnyWithValue(a)
		if err != nil {
			return nil, err
		}
		res.Grants = append(res.Grants, &authz.Grant{Authorization: anyAuth})
	}
	if len(s.nextKey) > 0 {
		res.Pagination = &query.PageResponse{NextKey: s.nextKey}
	}
	return res, nil
}

// TestGrantsDecodesStakeAuthorization reads a delegate grant. Before the
// client registered the staking types, the decode of this grant failed.
// Then each snapshot of a grantee with a delegate grant failed.
func TestGrantsDecodesStakeAuthorization(t *testing.T) {
	granter := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	grantee := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	stake, err := stakingtypes.NewStakeAuthorization([]sdk.ValAddress{sdk.ValAddress(granter)}, nil,
		stakingtypes.AuthorizationType_AUTHORIZATION_TYPE_DELEGATE, nil)
	if err != nil {
		t.Fatal(err)
	}
	withdraw := sdk.MsgTypeURL(&distrtypes.MsgWithdrawDelegatorReward{})
	c := fakeNode(t, func(srv *grpc.Server) {
		authz.RegisterQueryServer(srv, &authzServer{grants: []authz.Authorization{
			authz.NewGenericAuthorization(withdraw), stake,
		}})
	})
	got, err := c.grants(context.Background(), granter, grantee)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got[withdraw].Authorization.(*authz.GenericAuthorization); !ok {
		t.Fatalf("withdraw grant = %T", got[withdraw].Authorization)
	}
	sa, ok := got[sdk.MsgTypeURL(&stakingtypes.MsgDelegate{})].Authorization.(*stakingtypes.StakeAuthorization)
	if !ok {
		t.Fatalf("delegate grant = %T", got[sdk.MsgTypeURL(&stakingtypes.MsgDelegate{})].Authorization)
	}
	if l := sa.GetAllowList().GetAddress(); len(l) != 1 || l[0] != sdk.ValAddress(granter).String() {
		t.Fatalf("allow list = %v", l)
	}
}

// TestGrantsBoundsPagination checks that a node cannot return pages forever.
func TestGrantsBoundsPagination(t *testing.T) {
	granter := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	grantee := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	withdraw := authz.NewGenericAuthorization(sdk.MsgTypeURL(&distrtypes.MsgWithdrawDelegatorReward{}))
	c := fakeNode(t, func(srv *grpc.Server) {
		authz.RegisterQueryServer(srv, &authzServer{grants: []authz.Authorization{withdraw}, nextKey: []byte("more")})
	})
	if _, err := c.grants(context.Background(), granter, grantee); err == nil {
		t.Fatal("expected error after the page limit")
	}
}

// TestGrantsRejectsUnknownStakeType checks that a StakeAuthorization with
// an authorization type that is not known gives an error. Before this
// check, MsgTypeURL caused a panic.
func TestGrantsRejectsUnknownStakeType(t *testing.T) {
	granter := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	grantee := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	for name, typ := range map[string]stakingtypes.AuthorizationType{
		"unspecified": stakingtypes.AuthorizationType_AUTHORIZATION_TYPE_UNSPECIFIED,
		"unknown":     stakingtypes.AuthorizationType(99),
	} {
		t.Run(name, func(t *testing.T) {
			stake := &stakingtypes.StakeAuthorization{AuthorizationType: typ}
			c := fakeNode(t, func(srv *grpc.Server) {
				authz.RegisterQueryServer(srv, &authzServer{grants: []authz.Authorization{stake}})
			})
			if got, err := c.grants(context.Background(), granter, grantee); err == nil {
				t.Fatalf("got %v, want error", got)
			}
		})
	}
}

type distrServer struct {
	distrtypes.UnimplementedQueryServer
	withdraw string
}

func (s distrServer) DelegatorWithdrawAddress(context.Context, *distrtypes.QueryDelegatorWithdrawAddressRequest) (*distrtypes.QueryDelegatorWithdrawAddressResponse, error) {
	return &distrtypes.QueryDelegatorWithdrawAddressResponse{WithdrawAddress: s.withdraw}, nil
}

// TestWithdrawAddress checks that an empty or incorrect withdraw address
// from the node is an error.
func TestWithdrawAddress(t *testing.T) {
	addr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	for name, tc := range map[string]struct {
		reply string
		ok    bool
	}{
		"valid":   {addr.String(), true},
		"empty":   {"", false},
		"valoper": {sdk.ValAddress(addr).String(), false},
	} {
		t.Run(name, func(t *testing.T) {
			c := fakeNode(t, func(srv *grpc.Server) {
				distrtypes.RegisterQueryServer(srv, &distrServer{withdraw: tc.reply})
			})
			got, err := c.withdrawAddress(context.Background(), addr)
			switch {
			case tc.ok && (err != nil || !got.Equals(addr)):
				t.Fatalf("got %s, %v; want %s", got, err, addr)
			case !tc.ok && err == nil:
				t.Fatalf("got %s, want error", got)
			}
		})
	}
}

// cmtServer returns one block for each request.
type cmtServer struct {
	cmtservice.UnimplementedServiceServer
}

func (cmtServer) GetLatestBlock(context.Context, *cmtservice.GetLatestBlockRequest) (*cmtservice.GetLatestBlockResponse, error) {
	return &cmtservice.GetLatestBlockResponse{SdkBlock: &cmtservice.Block{
		Header: cmtservice.Header{ChainID: "sovr-1", Height: 100, Time: time.Unix(1_800_000_000, 0)},
	}}, nil
}

// stakingServer returns val for each validator query.
type stakingServer struct {
	stakingtypes.UnimplementedQueryServer
	val stakingtypes.Validator
}

func (s stakingServer) Validator(context.Context, *stakingtypes.QueryValidatorRequest) (*stakingtypes.QueryValidatorResponse, error) {
	return &stakingtypes.QueryValidatorResponse{Validator: s.val}, nil
}

// rewardsServer returns fixed distribution replies.
type rewardsServer struct {
	distrtypes.UnimplementedQueryServer
	outstanding sdk.DecCoins
	commission  sdk.DecCoins
	delegation  []distrtypes.DelegationDelegatorReward
	withdraw    string
}

func (s rewardsServer) ValidatorOutstandingRewards(context.Context, *distrtypes.QueryValidatorOutstandingRewardsRequest) (*distrtypes.QueryValidatorOutstandingRewardsResponse, error) {
	return &distrtypes.QueryValidatorOutstandingRewardsResponse{
		Rewards: distrtypes.ValidatorOutstandingRewards{Rewards: s.outstanding},
	}, nil
}

func (s rewardsServer) DelegatorWithdrawAddress(context.Context, *distrtypes.QueryDelegatorWithdrawAddressRequest) (*distrtypes.QueryDelegatorWithdrawAddressResponse, error) {
	return &distrtypes.QueryDelegatorWithdrawAddressResponse{WithdrawAddress: s.withdraw}, nil
}

func (s rewardsServer) ValidatorCommission(context.Context, *distrtypes.QueryValidatorCommissionRequest) (*distrtypes.QueryValidatorCommissionResponse, error) {
	return &distrtypes.QueryValidatorCommissionResponse{
		Commission: distrtypes.ValidatorAccumulatedCommission{Commission: s.commission},
	}, nil
}

func (s rewardsServer) DelegationTotalRewards(context.Context, *distrtypes.QueryDelegationTotalRewardsRequest) (*distrtypes.QueryDelegationTotalRewardsResponse, error) {
	return &distrtypes.QueryDelegationTotalRewardsResponse{Rewards: s.delegation}, nil
}

// hostileCodec sends raw bytes for one response type, as a node that controls
// the wire bytes can. The normal marshal writes "0" for a nil amount. Thus,
// only hand-made bytes can leave an amount field out.
type hostileCodec struct {
	encoding.Codec
	rawMsg any
	raw    []byte
}

func (c hostileCodec) Marshal(v any) ([]byte, error) {
	if reflect.TypeOf(v) == reflect.TypeOf(c.rawMsg) {
		return c.raw, nil
	}
	return c.Codec.Marshal(v)
}

// protoField wraps b in a length-delimited protobuf field with tag. The test
// fields are shorter than 128 bytes.
func protoField(tag byte, b []byte) []byte {
	return append([]byte{tag, byte(len(b))}, b...)
}

// fakeNodeWithCodec is fakeNode with a wrapper around the server codec.
func fakeNodeWithCodec(t *testing.T, wrap func(encoding.Codec) encoding.Codec, register func(*grpc.Server)) *Client {
	t.Helper()
	ln := bufconn.Listen(1 << 20)
	c, err := Dial("passthrough:///bufnet", true, grpc.WithContextDialer(
		func(ctx context.Context, _ string) (net.Conn, error) { return ln.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	base := protoNamedCodec{c.cdc.(*codec.ProtoCodec).GRPCCodec()}
	srv := grpc.NewServer(grpc.ForceServerCodec(wrap(base)))
	register(srv)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(srv.Stop)
	return c
}

// TestDecAmountRejectsNilAmount checks that a coin with no amount gives an
// error, and not a panic in TruncateInt.
func TestDecAmountRejectsNilAmount(t *testing.T) {
	if _, err := decAmount(sdk.DecCoins{{Denom: "usovr"}}, "usovr"); err == nil {
		t.Fatal("expected error for a coin with no amount")
	}
	got, err := decAmount(sdk.DecCoins{{Denom: "usovr", Amount: math.LegacyNewDec(3)}}, "usovr")
	if err != nil || !got.Equal(math.NewInt(3)) {
		t.Fatalf("decAmount = %v, %v; want 3", got, err)
	}
}

// TestSnapshotNoTokensIsError checks that a validator reply with no tokens
// gives an error, and not a panic.
func TestSnapshotNoTokensIsError(t *testing.T) {
	valoper := sdk.ValAddress(secp256k1.GenPrivKey().PubKey().Address())
	c := fakeNodeWithCodec(t, func(base encoding.Codec) encoding.Codec {
		// QueryValidatorResponse{validator: {}}. An empty Validator has a nil
		// Tokens field.
		return hostileCodec{Codec: base, rawMsg: &stakingtypes.QueryValidatorResponse{}, raw: []byte{0x0a, 0x00}}
	}, func(srv *grpc.Server) {
		cmtservice.RegisterServiceServer(srv, &cmtServer{})
		stakingtypes.RegisterQueryServer(srv, &stakingServer{})
	})
	if _, err := c.Snapshot(context.Background(), valoper, "usovr", nil); err == nil {
		t.Fatal("expected error for missing tokens")
	}
}

// TestSnapshotNilRewardAmountIsError checks that an outstanding reward with
// no amount gives an error, and not a panic.
func TestSnapshotNilRewardAmountIsError(t *testing.T) {
	pub := secp256k1.GenPrivKey().PubKey()
	addr := sdk.AccAddress(pub.Address())
	valoper := sdk.ValAddress(addr)
	// QueryValidatorOutstandingRewardsResponse{rewards: {rewards: [{denom:"usovr"}]}}
	decCoin := protoField(0x0a, []byte("usovr"))
	raw := protoField(0x0a, protoField(0x0a, decCoin))
	c := fakeNodeWithCodec(t, func(base encoding.Codec) encoding.Codec {
		return hostileCodec{Codec: base, rawMsg: &distrtypes.QueryValidatorOutstandingRewardsResponse{}, raw: raw}
	}, func(srv *grpc.Server) {
		cmtservice.RegisterServiceServer(srv, &cmtServer{})
		stakingtypes.RegisterQueryServer(srv, &stakingServer{val: stakingtypes.Validator{
			OperatorAddress: valoper.String(), Status: stakingtypes.Bonded, Tokens: math.NewInt(1),
		}})
		authtypes.RegisterQueryServer(srv, &authServer{info: &authtypes.BaseAccount{Address: addr.String()}})
		banktypes.RegisterQueryServer(srv, &bankServer{})
		distrtypes.RegisterQueryServer(srv, &rewardsServer{})
	})
	if _, err := c.Snapshot(context.Background(), valoper, "usovr", nil); err == nil {
		t.Fatal("expected error for missing reward amount")
	}
}

// TestSnapshotValidReply checks that the new checks allow a correct reply.
func TestSnapshotValidReply(t *testing.T) {
	pub := secp256k1.GenPrivKey().PubKey()
	addr := sdk.AccAddress(pub.Address())
	valoper := sdk.ValAddress(addr)
	r := &rewardsServer{
		outstanding: sdk.DecCoins{{Denom: "usovr", Amount: math.LegacyNewDec(6)}},
		commission:  sdk.DecCoins{{Denom: "usovr", Amount: math.LegacyNewDec(2)}},
		delegation: []distrtypes.DelegationDelegatorReward{
			{ValidatorAddress: valoper.String(), Reward: sdk.DecCoins{{Denom: "usovr", Amount: math.LegacyNewDec(1)}}},
		},
	}
	c := fakeNode(t, func(srv *grpc.Server) {
		cmtservice.RegisterServiceServer(srv, &cmtServer{})
		stakingtypes.RegisterQueryServer(srv, &stakingServer{val: stakingtypes.Validator{
			OperatorAddress: valoper.String(), Status: stakingtypes.Bonded, Tokens: math.NewInt(42),
		}})
		authtypes.RegisterQueryServer(srv, &authServer{info: &authtypes.BaseAccount{Address: addr.String()}})
		banktypes.RegisterQueryServer(srv, &bankServer{})
		distrtypes.RegisterQueryServer(srv, r)
	})
	r.withdraw = addr.String()
	s, err := c.Snapshot(context.Background(), valoper, "usovr", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := math.NewInt(42)
	if !s.Tokens.Equal(want) || !s.Outstanding.Equal(math.NewInt(6)) || !s.Commission.Equal(math.NewInt(2)) || !s.SelfRewards.Equal(math.NewInt(1)) {
		t.Fatalf("snapshot = tokens %s outstanding %s commission %s self %s", s.Tokens, s.Outstanding, s.Commission, s.SelfRewards)
	}
	if !s.WithdrawAddress.Equals(addr) {
		t.Fatalf("withdraw address = %s (%v), want %s", s.WithdrawAddress, s.WithdrawAddressErr, addr)
	}
}

// TestTxHash checks the tx hash against a known SHA-256 value.
func TestTxHash(t *testing.T) {
	got := txHash([]byte("abc"))
	want := "BA7816BF8F01CFEA414140DE5DAE2223B00361A396177A9CB410FF61F20015AD"
	if got != want {
		t.Fatalf("txHash = %q, want %q", got, want)
	}
}

// broadcastServer returns hash for each broadcast.
type broadcastServer struct {
	txtypes.UnimplementedServiceServer
	hash string
}

func (s broadcastServer) BroadcastTx(context.Context, *txtypes.BroadcastTxRequest) (*txtypes.BroadcastTxResponse, error) {
	return &txtypes.BroadcastTxResponse{TxResponse: &sdk.TxResponse{TxHash: s.hash}}, nil
}

// TestBroadcastVerifiesHash checks that a tx hash that is not the local hash
// of the tx bytes is an error. The node can still have the tx. Thus, Broadcast
// also returns the local hash.
func TestBroadcastVerifiesHash(t *testing.T) {
	txBytes := []byte("signed tx")
	want := txHash(txBytes)
	for name, tc := range map[string]struct {
		hash string
		ok   bool
	}{
		"match": {want, true},
		"wrong": {"DEADBEEF", false},
		"empty": {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			c := fakeNode(t, func(srv *grpc.Server) {
				txtypes.RegisterServiceServer(srv, &broadcastServer{hash: tc.hash})
			})
			got, err := c.Broadcast(context.Background(), txBytes)
			switch {
			case tc.ok && (err != nil || got != want):
				t.Fatalf("Broadcast = %q, %v; want %q", got, err, want)
			case !tc.ok && (!errors.Is(err, ErrBroadcastUnknown) || got != want):
				t.Fatalf("Broadcast = %q, %v; want %q and ErrBroadcastUnknown", got, err, want)
			}
		})
	}
}

// getTxServer returns hash for each get tx.
type getTxServer struct {
	txtypes.UnimplementedServiceServer
	hash string
}

func (s getTxServer) GetTx(context.Context, *txtypes.GetTxRequest) (*txtypes.GetTxResponse, error) {
	return &txtypes.GetTxResponse{TxResponse: &sdk.TxResponse{TxHash: s.hash}}, nil
}

// TestWaitTxVerifiesHash checks that the claimer rejects a tx reply that is
// not for the requested hash.
func TestWaitTxVerifiesHash(t *testing.T) {
	for name, tc := range map[string]struct {
		reply string
		want  string
		ok    bool
	}{
		"match": {"ABCD", "ABCD", true},
		"wrong": {"DEAD", "ABCD", false},
		"empty": {"", "ABCD", false},
	} {
		t.Run(name, func(t *testing.T) {
			c := fakeNode(t, func(srv *grpc.Server) {
				txtypes.RegisterServiceServer(srv, &getTxServer{hash: tc.reply})
			})
			res, err := c.WaitTx(context.Background(), tc.want)
			switch {
			case tc.ok && err != nil:
				t.Fatalf("WaitTx = %v, want nil", err)
			case !tc.ok && (err == nil || res != nil):
				t.Fatalf("WaitTx = %v, %v; want nil and an error", res, err)
			}
		})
	}
}

// stalledDistrServer waits for the cancel of the request.
type stalledDistrServer struct {
	distrtypes.UnimplementedQueryServer
}

func (stalledDistrServer) DelegatorWithdrawAddress(ctx context.Context, _ *distrtypes.QueryDelegatorWithdrawAddressRequest) (*distrtypes.QueryDelegatorWithdrawAddressResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestWithdrawAddressTimeout checks that a stalled withdraw address query
// fails by its own timeout. The parent context must stay valid for the
// required queries.
func TestWithdrawAddressTimeout(t *testing.T) {
	old := withdrawAddressTimeout
	withdrawAddressTimeout = 50 * time.Millisecond
	t.Cleanup(func() { withdrawAddressTimeout = old })
	c := fakeNode(t, func(srv *grpc.Server) {
		distrtypes.RegisterQueryServer(srv, &stalledDistrServer{})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	if _, err := c.withdrawAddress(ctx, addr); err == nil {
		t.Fatal("expected a timeout error")
	}
	if ctx.Err() != nil {
		t.Fatalf("parent context expired: %v", ctx.Err())
	}
}

// failingBroadcastServer returns an error for each broadcast.
type failingBroadcastServer struct {
	txtypes.UnimplementedServiceServer
}

func (failingBroadcastServer) BroadcastTx(context.Context, *txtypes.BroadcastTxRequest) (*txtypes.BroadcastTxResponse, error) {
	return nil, status.Error(codes.Unavailable, "connection reset")
}

// TestBroadcastTransportErrorIsUnknown checks that a failed broadcast call
// returns the local hash. The node can have the tx.
func TestBroadcastTransportErrorIsUnknown(t *testing.T) {
	txBytes := []byte("signed tx")
	c := fakeNode(t, func(srv *grpc.Server) {
		txtypes.RegisterServiceServer(srv, &failingBroadcastServer{})
	})
	got, err := c.Broadcast(context.Background(), txBytes)
	if got != txHash(txBytes) || !errors.Is(err, ErrBroadcastUnknown) || status.Code(err) != codes.Unavailable {
		t.Fatalf("Broadcast = %q, %v; want the local hash, ErrBroadcastUnknown, and Unavailable", got, err)
	}
}
