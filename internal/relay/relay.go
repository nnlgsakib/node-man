// Package relay: node-man relay LISTEN TARGET forwards TCP connections. A bootstrap node behind
// NAT is reached through a server with a public IP: the relay runs there on a host port and
// forwards to the node's Service.
package relay

import (
	"io"
	"log"
	"net"
	"time"
)

func Run(listen, target string) error {
	l, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	log.Printf("relay %s to %s", listen, target)
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go pipe(c, target)
	}
}

func pipe(c net.Conn, target string) {
	defer c.Close()
	t, err := net.DialTimeout("tcp", target, 10*time.Second)
	if err != nil {
		log.Printf("relay: %v", err)
		return
	}
	defer t.Close()
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) { io.Copy(dst, src); done <- struct{}{} }
	go cp(t, c)
	go cp(c, t)
	<-done // one side closed: close both
}
