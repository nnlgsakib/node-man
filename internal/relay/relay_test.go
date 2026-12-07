package relay

import (
	"bufio"
	"net"
	"testing"
)

func TestRelay(t *testing.T) {
	echo, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); l, _ := bufio.NewReader(c).ReadString('\n'); c.Write([]byte("re:" + l)) }()
		}
	}()
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := free.Addr().String()
	free.Close()
	go Run(addr, echo.Addr().String())
	var c net.Conn
	var err error
	for range 100 {
		if c, err = net.Dial("tcp", addr); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	c.Write([]byte("hi\n"))
	got, _ := bufio.NewReader(c).ReadString('\n')
	if got != "re:hi\n" {
		t.Fatalf("%q", got)
	}
}
