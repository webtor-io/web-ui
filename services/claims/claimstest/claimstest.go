// Package claimstest serves a claims-provider over real gRPC in front of
// web-ui's real claims cache, for tests.
package claimstest

import (
	"context"
	"flag"
	"net"
	"sync"
	"testing"

	"github.com/pkg/errors"
	"github.com/urfave/cli"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"
	"google.golang.org/grpc"

	"github.com/webtor-io/web-ui/services/claims"
)

// Free is the answer for a free account whose tier may try trials.
func Free(trials ...*proto.Trial) *claims.Data {
	return &claims.Data{
		Context: &proto.Context{Tier: &proto.Tier{Id: 0, Name: "free"}},
		Claims:  &proto.Claims{Trials: trials},
	}
}

// Fake answers every request with what the function given to Set returns.
type Fake struct {
	proto.UnimplementedClaimsProviderServer
	mu     sync.Mutex
	answer func(*proto.GetRequest) *proto.GetResponse
}

// Set changes the answer from now on.
func (f *Fake) Set(answer func(*proto.GetRequest) *proto.GetResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = answer
}

func (f *Fake) Get(_ context.Context, r *proto.GetRequest) (*proto.GetResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.answer == nil {
		return nil, errors.New("claimstest: no answer set")
	}
	return f.answer(r), nil
}

// Serve starts p on 127.0.0.1:0 and returns the claims cache that asks it,
// built as serve does from --claims-provider-host/port. pg is the
// middleware's database for the tier write; &cs.PG{} writes nothing. The
// server and the client stop with t.
func Serve(t testing.TB, p proto.ClaimsProviderServer, pg *cs.PG) *claims.Claims {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	proto.RegisterClaimsProviderServer(srv, p)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	host, port, _ := net.SplitHostPort(lis.Addr().String())
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, fl := range claims.RegisterClientFlags(nil) {
		fl.Apply(fs)
	}
	if err := fs.Parse([]string{"--claims-provider-host=" + host, "--claims-provider-port=" + port}); err != nil {
		t.Fatal(err)
	}
	c := cli.NewContext(cli.NewApp(), fs, nil)
	cl := claims.NewClient(c)
	t.Cleanup(cl.Close)
	return claims.New(c, cl, pg)
}
