package remotemodule

import (
	"io"
	"net"
	"sync"
	"time"
)

// Process is a running module.
type Process struct {
	Conn   net.Conn      // its standard input and output, as one connection
	Status io.Reader     // its standard error
	Done   chan struct{} // closed when it has exited
	stop   func()
	once   sync.Once
	files  []io.Closer // the ends of the pipes that are still read after the end
}

// NewProcess is for tests: a module without a process. stop has to close done.
func NewProcess(conn net.Conn, status io.Reader, done chan struct{}, stop func()) *Process {
	return &Process{Conn: conn, Status: status, Done: done, stop: stop}
}

// Stop ends the module and waits until it is gone.
func (p *Process) Stop() {
	p.once.Do(p.stop)
	<-p.Done
}

// Release closes what is left of a module that has ended, after the last of Conn and Status was read.
func (p *Process) Release() {
	for _, f := range p.files {
		f.Close()
	}
}

// pipes is the two pipes as a connection. Pipes have no deadlines: a module that takes nothing any more is ended by Stop.
type pipes struct {
	in  io.ReadCloser
	out io.WriteCloser
	end func()
}

func (p *pipes) Read(b []byte) (int, error)       { return p.in.Read(b) }
func (p *pipes) Write(b []byte) (int, error)      { return p.out.Write(b) }
func (p *pipes) Close() error                     { p.end(); return nil }
func (p *pipes) LocalAddr() net.Addr              { return pipeAddr{} }
func (p *pipes) RemoteAddr() net.Addr             { return pipeAddr{} }
func (p *pipes) SetDeadline(time.Time) error      { return nil }
func (p *pipes) SetReadDeadline(time.Time) error  { return nil }
func (p *pipes) SetWriteDeadline(time.Time) error { return nil }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "module" }
