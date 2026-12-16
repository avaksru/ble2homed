package proxydiscovery

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"time"

	"github.com/hashicorp/mdns"
	"github.com/rs/zerolog"
)

// Browser runs one round of mDNS queries for Service.
type Browser interface {
	Browse(ctx context.Context) ([]Entry, error)
}

// queryTimeout is how long one query waits for answers.
const queryTimeout = 3 * time.Second

// MDNSBrowser queries over multicast DNS (github.com/hashicorp/mdns), on
// the named interfaces or, without names, on the one the system picks.
// Only IPv4 is used: the proxies are connected over IPv4.
type MDNSBrowser struct {
	Interfaces []string
	Timeout    time.Duration
	Logger     zerolog.Logger
}

// Browse sends the query on every interface and returns the entries that
// answered, deduplicated by instance name. It fails only when no interface
// could be queried.
func (b *MDNSBrowser) Browse(ctx context.Context) ([]Entry, error) {
	timeout := b.Timeout
	if timeout <= 0 {
		timeout = queryTimeout
	}
	var ifaces []*net.Interface
	if len(b.Interfaces) == 0 {
		ifaces = []*net.Interface{nil}
	}
	var errs []error
	for _, name := range b.Interfaces {
		ifi, err := net.InterfaceByName(name)
		if err != nil {
			errs = append(errs, fmt.Errorf("interface %s: %w", name, err))
			continue
		}
		ifaces = append(ifaces, ifi)
	}

	seen := map[string]bool{}
	var out []Entry
	queried := 0
	for _, ifi := range ifaces {
		if ctx.Err() != nil {
			break
		}
		entries, err := b.query(ctx, ifi, timeout)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		queried++
		for _, e := range entries {
			if k := strings.ToLower(e.Name); !seen[k] {
				seen[k] = true
				out = append(out, e)
			}
		}
	}
	if queried == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	for _, err := range errs {
		b.Logger.Warn().Err(err).Msg("mDNS query failed on an interface")
	}
	return out, nil
}

func (b *MDNSBrowser) query(ctx context.Context, ifi *net.Interface, timeout time.Duration) ([]Entry, error) {
	// Query does not block on the channel: whatever does not fit is lost.
	ch := make(chan *mdns.ServiceEntry, 256)
	params := mdns.DefaultParams(Service)
	params.Entries = ch
	params.Timeout = timeout
	params.Interface = ifi
	params.DisableIPv6 = true
	params.Logger = log.New(logWriter{b.Logger}, "", 0)
	err := mdns.QueryContext(ctx, params)
	close(ch)
	if err != nil {
		if ifi != nil {
			return nil, fmt.Errorf("mDNS query on %s: %w", ifi.Name, err)
		}
		return nil, fmt.Errorf("mDNS query: %w", err)
	}
	var out []Entry
	for se := range ch {
		out = append(out, Entry{
			Name: se.Name,
			Host: se.Host,
			IPv4: se.AddrV4,
			Port: se.Port,
			TXT:  append([]string(nil), se.InfoFields...),
		})
	}
	return out, nil
}

// logWriter sends the messages of the mDNS library to the debug log.
type logWriter struct{ l zerolog.Logger }

func (w logWriter) Write(p []byte) (int, error) {
	w.l.Debug().Str("component", "mdns").Msg(strings.TrimSpace(string(p)))
	return len(p), nil
}
