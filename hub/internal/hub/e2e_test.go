package hub

import (
	"context"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/Asmodeus8/gridnest/hub/internal/broker"
	"github.com/Asmodeus8/gridnest/hub/internal/config"
	"github.com/Asmodeus8/gridnest/hub/internal/store"
)

func TestHubOverRealBroker(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	b, err := broker.New(addr, nil, quiet)
	if err != nil {
		t.Fatal(err)
	}
	go b.Serve()
	defer b.Close()
	cfg, _ := config.Parse([]byte(cfgYAML))
	st, _ := store.Open(filepath.Join(t.TempDir(), "e.db"))
	defer st.Close()
	h := New(cfg, st, b, quiet)
	b.Subscribe("gridnest/#", h.Handle)
	time.Sleep(50 * time.Millisecond)

	c := paho.NewClient(paho.NewClientOptions().AddBroker("tcp://" + addr).SetClientID("node-b"))
	if tok := c.Connect(); tok.WaitTimeout(2*time.Second) && tok.Error() != nil {
		t.Fatal(tok.Error())
	}
	defer c.Disconnect(50)
	cfgCh := make(chan string, 1)
	setCh := make(chan string, 4)
	c.Subscribe("gridnest/node-b/config", 1, func(_ paho.Client, m paho.Message) { cfgCh <- string(m.Payload()) }).Wait()
	c.Subscribe("gridnest/node-b/ch/+/set", 1, func(_ paho.Client, m paho.Message) { setCh <- string(m.Payload()) }).Wait()
	c.Publish("gridnest/node-b/status", 1, true, `{"online":true}`).Wait()
	select {
	case <-cfgCh:
	case <-time.After(2 * time.Second):
		t.Fatal("no config pushed: hub is stuck")
	}
	done := make(chan struct{})
	go func() {
		h.Tick(context.Background())
		h.State()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("tick deadlocked")
	}
	select {
	case v := <-setCh:
		if v != "1" {
			t.Fatalf("got %q", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("relay command never arrived")
	}
}
