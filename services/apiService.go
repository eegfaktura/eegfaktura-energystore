package services

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"at.ourproject/energystore/internal/logging/glog"
	protobuf "at.ourproject/energystore/protoc"
	"github.com/spf13/viper"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials/insecure"
)

// One connection to the master data service for the whole process, made at the first call. grpc.Dial returns
// at once and connects in the background; while the master service is down a call fails fast, and the
// reconnect backoff (up to 1 s) keeps a restart of the master service as brief for a request as the former dial
// per request. No keepalive.
var (
	masterMu   sync.Mutex
	masterConn *grpc.ClientConn
)

func masterClient() (protobuf.ApiServiceClient, error) {
	masterMu.Lock()
	defer masterMu.Unlock()
	if masterConn == nil {
		conn, err := grpc.Dial(viper.GetString("services.master-server"), grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithConnectParams(grpc.ConnectParams{
				Backoff:           backoff.Config{BaseDelay: 100 * time.Millisecond, Multiplier: 1.6, Jitter: 0.2, MaxDelay: time.Second},
				MinConnectTimeout: 5 * time.Second,
			}))
		if err != nil {
			return nil, err
		}
		masterConn = conn
	}
	return protobuf.NewApiServiceClient(masterConn), nil
}

// ResetMasterClient closes the connection; the next call connects to the address configured then. For tests,
// which point services.master-server at a server of their own.
func ResetMasterClient() {
	masterMu.Lock()
	defer masterMu.Unlock()
	if masterConn != nil {
		_ = masterConn.Close()
		masterConn = nil
	}
}

func RequestActiveMeteringPoints(ctx context.Context, tenant string, from, to *uint64) ([]*protobuf.MeteringPoint, error) {
	c, err := masterClient()
	if err != nil {
		glog.ErrorContext(ctx, err)
		return nil, err
	}

	callCtx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	defer cancel()

	request := &protobuf.MeteringRequest{
		Tenant: tenant,
		Status: 0,
		From:   from,
		To:     to,
	}

	r, err := c.MasterData_MeteringPoint(callCtx, request)
	glog.V(5).Infof("Response from MASTER-DATA Service: %d metering points", len(r.GetMeteringPoints()))
	if r == nil {
		if err != nil {
			glog.ErrorContext(ctx, fmt.Sprintf("Error Servicecall: %v", err))
		}
		glog.ErrorContext(ctx, errors.New("error fetch Meteringpoints"))
		return nil, errors.New("error fetch Meteringpoints")
	}
	return r.MeteringPoints, err
}
