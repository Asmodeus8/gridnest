package broker

import (
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
)

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func start(t *testing.T) (*Broker, string) {
	addr := freeAddr(t)
	b, err := New(addr, map[string]string{"node-a": "pa", "node-b": "pb", "gridnest-sim": "ps"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	go b.Serve()
	t.Cleanup(func() { b.Close() })
	time.Sleep(50 * time.Millisecond)
	return b, "tcp://" + addr
}

func client(t *testing.T, url, user, pass string) (paho.Client, error) {
	c := paho.NewClient(paho.NewClientOptions().AddBroker(url).SetClientID(user + "-test").SetUsername(user).SetPassword(pass).SetConnectTimeout(2 * time.Second))
	tok := c.Connect()
	tok.WaitTimeout(3 * time.Second)
	if tok.Error() == nil {
		t.Cleanup(func() { c.Disconnect(50) })
	}
	return c, tok.Error()
}

func TestRejectsBadPassword(t *testing.T) {
	_, url := start(t)
	if _, err := client(t, url, "node-a", "wrong"); err == nil {
		t.Fatal("bad password must be refused")
	}
}

func TestNodeCanOnlyWriteItsOwnTopics(t *testing.T) {
	b, url := start(t)
	var mu sync.Mutex
	got := map[string]string{}
	b.Subscribe("gridnest/#", func(topic string, payload []byte) {
		mu.Lock()
		got[topic] = string(payload)
		mu.Unlock()
	})
	a, err := client(t, url, "node-a", "pa")
	if err != nil {
		t.Fatal(err)
	}
	a.Publish("gridnest/node-a/ch/0/meter", 1, false, "mine").WaitTimeout(time.Second)
	a.Publish("gridnest/node-b/ch/0/set", 1, false, "1").WaitTimeout(time.Second)
	a.Publish("gridnest/site/soc", 1, false, "5").WaitTimeout(time.Second)
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if got["gridnest/node-a/ch/0/meter"] != "mine" {
		t.Fatalf("own topic should pass: %v", got)
	}
	if _, ok := got["gridnest/node-b/ch/0/set"]; ok {
		t.Fatal("node-a must not command node-b")
	}
	if _, ok := got["gridnest/site/soc"]; ok {
		t.Fatal("node-a must not spoof battery state")
	}
}

func TestHubCommandReachesNode(t *testing.T) {
	b, url := start(t)
	c, err := client(t, url, "node-b", "pb")
	if err != nil {
		t.Fatal(err)
	}
	recv := make(chan string, 1)
	c.Subscribe("gridnest/node-b/ch/+/set", 1, func(_ paho.Client, m paho.Message) { recv <- string(m.Payload()) }).WaitTimeout(time.Second)
	b.Publish("gridnest/node-b/ch/0/set", []byte("0"), false, 1)
	select {
	case v := <-recv:
		if v != "0" {
			t.Fatalf("got %q", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("node never received the command")
	}
}
