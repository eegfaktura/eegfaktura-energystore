package services

import (
	"context"
	"net"
	"testing"

	protobuf "at.ourproject/energystore/protoc"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

type fakeMaster struct {
	protobuf.UnimplementedApiServiceServer
	requests []*protobuf.MeteringRequest
}

func (f *fakeMaster) MasterData_MeteringPoint(_ context.Context, r *protobuf.MeteringRequest) (*protobuf.MeteringPointReply, error) {
	f.requests = append(f.requests, r)
	return &protobuf.MeteringPointReply{MeteringPoints: []*protobuf.MeteringPoint{{MeteringPointId: "AT0001"}}}, nil
}

// pointAt sets services.master-server for the test and drops the connection before and after.
func pointAt(t *testing.T, addr string) {
	old := viper.Get("services.master-server")
	viper.Set("services.master-server", addr)
	ResetMasterClient()
	t.Cleanup(func() { viper.Set("services.master-server", old); ResetMasterClient() })
}

func TestRequestActiveMeteringPointsAsksTheMasterService(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	f := &fakeMaster{}
	srv := grpc.NewServer()
	protobuf.RegisterApiServiceServer(srv, f)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	pointAt(t, lis.Addr().String())
	from, to := uint64(1), uint64(2)

	for i := 0; i < 2; i++ { // the second call reuses the connection
		meters, err := RequestActiveMeteringPoints(context.Background(), "TE100200", &from, &to)
		require.NoError(t, err)
		require.Len(t, meters, 1)
	}
	require.Len(t, f.requests, 2)
	require.Equal(t, "TE100200", f.requests[0].Tenant)
	require.Equal(t, &from, f.requests[0].From)
}

// While the master service is down, a call returns an error.
func TestRequestActiveMeteringPointsFailsWhenMasterIsDown(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := lis.Addr().String()
	require.NoError(t, lis.Close())

	old := viper.Get("master-server")
	viper.Set("master-server", addr)
	ResetMasterClient()
	t.Cleanup(func() { viper.Set("master-server", old); ResetMasterClient() })

	_, err = RequestActiveMeteringPoints(context.Background(), "TE100200", nil, nil)
	require.Error(t, err)
}

// A target grpc cannot parse is reported by the first call.
func TestRequestActiveMeteringPointsRejectsABrokenAddress(t *testing.T) {
	old := viper.Get("master-server")
	viper.Set("master-server", "unix://%zz")
	ResetMasterClient()
	t.Cleanup(func() { viper.Set("master-server", old); ResetMasterClient() })

	_, err := RequestActiveMeteringPoints(context.Background(), "TE100200", nil, nil)
	require.Error(t, err)
}
