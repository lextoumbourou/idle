//go:build linux

package idle

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"sync"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/screensaver"
	"github.com/jezek/xgb/xproto"
)

func init() {
	// xgb logs connection chatter (e.g. a missing ~/.Xauthority) straight to
	// stderr. Failures are already reported through returned errors.
	xgb.Logger = log.New(io.Discard, "", 0)
	x11Cache <- nil
}

type x11Session struct {
	conn *xgb.Conn
	root xproto.Drawable
}

var x11Cache = make(chan *x11Session, 1)
var x11Init sync.Mutex

func getX11(ctx context.Context) (time.Duration, error) {
	if os.Getenv("DISPLAY") == "" {
		return 0, errors.New("DISPLAY is not set")
	}
	var session *x11Session
	select {
	case session = <-x11Cache:
	case <-ctx.Done():
		return 0, ctx.Err()
	}

	var reusable *x11Session
	defer func() { x11Cache <- reusable }()
	if session == nil {
		conn, err := connectX11(ctx)
		if err != nil {
			return 0, err
		}
		session = &x11Session{conn: conn}
	}

	type result struct {
		duration time.Duration
		err      error
	}
	done := make(chan result, 1)
	go func() {
		duration, err := session.query()
		done <- result{duration, err}
	}()

	select {
	case reply := <-done:
		if reply.err != nil {
			session.conn.Close()
			return 0, reply.err
		}
		reusable = session
		return reply.duration, nil
	case <-ctx.Done():
		session.conn.Close()
		return 0, ctx.Err()
	}
}

func connectX11(ctx context.Context) (*xgb.Conn, error) {
	type result struct {
		conn *xgb.Conn
		err  error
	}
	ready := make(chan result)
	go func() {
		conn, err := xgb.NewConn()
		select {
		case ready <- result{conn, err}:
		case <-ctx.Done():
			if conn != nil {
				conn.Close()
			}
		}
	}()
	select {
	case connected := <-ready:
		if connected.err != nil {
			return nil, fmt.Errorf("connecting to X server: %w", connected.err)
		}
		return connected.conn, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (session *x11Session) query() (time.Duration, error) {
	if session.root == 0 {
		x11Init.Lock()
		err := screensaver.Init(session.conn)
		x11Init.Unlock()
		if err != nil {
			return 0, fmt.Errorf("MIT-SCREEN-SAVER extension: %w", err)
		}
		session.root = xproto.Drawable(xproto.Setup(session.conn).DefaultScreen(session.conn).Root)
	}
	reply, err := screensaver.QueryInfo(session.conn, session.root).Reply()
	if err != nil {
		return 0, fmt.Errorf("QueryInfo: %w", err)
	}
	return time.Duration(reply.MsSinceUserInput) * time.Millisecond, nil
}
