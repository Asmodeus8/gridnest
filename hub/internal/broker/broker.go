package broker

import (
	"log/slog"
	"strings"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"
)

type Broker struct {
	srv *mqtt.Server
}

func New(listen string, users map[string]string, log *slog.Logger) (*Broker, error) {
	srv := mqtt.New(&mqtt.Options{InlineClient: true, Logger: log.With("component", "mqtt")})
	if len(users) == 0 {
		if err := srv.AddHook(new(auth.AllowHook), nil); err != nil {
			return nil, err
		}
	} else {
		ledger := &auth.Ledger{}
		for u, p := range users {
			ledger.Auth = append(ledger.Auth, auth.AuthRule{Username: auth.RString(u), Password: auth.RString(p), Allow: true})
			filters := auth.Filters{"gridnest/#": auth.ReadWrite}
			if strings.HasPrefix(u, "node-") {
				filters = auth.Filters{auth.RString("gridnest/" + u + "/#"): auth.ReadWrite}
			}
			ledger.ACL = append(ledger.ACL, auth.ACLRule{Username: auth.RString(u), Filters: filters})
		}
		for u := range users {
			ledger.ACL = append(ledger.ACL, auth.ACLRule{Username: auth.RString(u), Filters: auth.Filters{"#": auth.Deny}})
		}
		if err := srv.AddHook(new(auth.Hook), &auth.Options{Ledger: ledger}); err != nil {
			return nil, err
		}
	}
	tcp := listeners.NewTCP(listeners.Config{ID: "tcp", Address: listen})
	if err := srv.AddListener(tcp); err != nil {
		return nil, err
	}
	return &Broker{srv: srv}, nil
}

func (b *Broker) Serve() error { return b.srv.Serve() }

func (b *Broker) Close() error { return b.srv.Close() }

func (b *Broker) Publish(topic string, payload []byte, retain bool, qos byte) error {
	return b.srv.Publish(topic, payload, retain, qos)
}

func (b *Broker) Subscribe(filter string, fn func(topic string, payload []byte)) error {
	return b.srv.Subscribe(filter, 1, func(cl *mqtt.Client, sub packets.Subscription, pk packets.Packet) {
		fn(pk.TopicName, pk.Payload)
	})
}
