package meowcaller

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/arthurhmarinho/zapterm/third_party/meowcaller/mlow"
	"github.com/arthurhmarinho/zapterm/third_party/meowcaller/relay"
	"github.com/arthurhmarinho/zapterm/third_party/meowcaller/rtp"
	"github.com/arthurhmarinho/zapterm/third_party/meowcaller/stun"
	waBinary "go.mau.fi/whatsmeow/binary"
)

// A ringing inbound 1:1 call sends no media, and Answer sends its <accept> exactly
// once, with or without the caller's <mute_v2>. Everything runs on a fake relay.

const (
	holdSelfLID = "111111111111111:0@lid"
	holdPeerLID = "222222222222222:0@lid"
)

// fakeRelay records what the media loop sends and feeds it inbound packets.
type fakeRelay struct {
	mu     sync.Mutex
	sent   [][]byte
	in     chan []byte
	closed chan struct{}
	once   sync.Once
}

func newFakeRelay() *fakeRelay {
	return &fakeRelay{in: make(chan []byte, 16), closed: make(chan struct{})}
}

func (r *fakeRelay) Send(data []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, append([]byte(nil), data...))
	return len(data), nil
}

func (r *fakeRelay) Recv(buf []byte) (int, error) {
	select {
	case p := <-r.in:
		return copy(buf, p), nil
	case <-r.closed:
		return 0, errors.New("fake relay closed")
	}
}

func (r *fakeRelay) Close() error {
	r.once.Do(func() { close(r.closed) })
	return nil
}

func (r *fakeRelay) count(kind relay.RelayPacketKind) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, p := range r.sent {
		if relay.ClassifyRelayPacket(p) == kind {
			n++
		}
	}
	return n
}

func (r *fakeRelay) media() int {
	r.mu.Lock()
	total := len(r.sent)
	r.mu.Unlock()
	return total - r.count(relay.RelayPacketStun)
}

type countingSource struct {
	mu    sync.Mutex
	reads int
}

func (s *countingSource) ReadFrame() ([]float32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	return make([]float32, FrameSamples), nil
}

func (s *countingSource) Close() error { return nil }

func (s *countingSource) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

type countingSink struct {
	mu     sync.Mutex
	frames int
}

func (s *countingSink) WriteFrame([]float32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frames++
	return nil
}

func (s *countingSink) Close() error { return nil }

func (s *countingSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.frames
}

// stanzas records the call signaling the engine sends.
type stanzas struct {
	mu   sync.Mutex
	tags []string
}

func (s *stanzas) send(_ context.Context, node waBinary.Node) error {
	s.add(callChildTag(node))
	return nil
}

func (s *stanzas) add(tag string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tags = append(s.tags, tag)
}

func (s *stanzas) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tags)
}

func callChildTag(node waBinary.Node) string {
	if kids := node.GetChildren(); len(kids) > 0 {
		return kids[0].Tag
	}
	return node.Tag
}

// startFakeMedia brings up the real media loop for the engine's call "CID" on a fake relay.
func startFakeMedia(t *testing.T, eng *engine) *fakeRelay {
	t.Helper()
	link := newFakeRelay()
	ping := stun.BuildWhatsappPing([12]byte{1})
	allocate := append([]byte{0x00, 0x03}, ping[2:]...)
	eng.dialRelays = func(context.Context, *relayData, [9]uint32, bool, bool) (*relayFanout, error) {
		return newRelayFanout([]relayLink{link}, [][]byte{allocate}, []string{"fake"}), nil
	}
	m := eng.calls["CID"]
	m.callKey = iota32()
	m.selfLID, m.peerLID = holdSelfLID, holdPeerLID
	m.relay = &relayData{}
	t.Cleanup(func() {
		eng.finishCall("CID", "test over")
		link.Close()
	})
	eng.maybeStartMedia("CID")
	return link
}

// peerAudio returns n audio packets as the caller's device would send them.
func peerAudio(t *testing.T, n int) [][]byte {
	t.Helper()
	ssrcs, err := rtp.DeriveWasmRelayStreamSsrcs("CID", rtp.FormatE2ESrtpParticipantID(holdPeerLID))
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := NewMediaPipeline(iota32(), holdPeerLID, holdSelfLID, ssrcs[0], FrameSamples)
	if err != nil {
		t.Fatal(err)
	}
	enc := mlow.NewMlowEncoder()
	tone := make([]float32, FrameSamples)
	for i := range tone {
		tone[i] = float32(0.3 * math.Sin(2*math.Pi*440*float64(i)/SampleRate))
	}
	var out [][]byte
	for range n {
		payload, err := enc.Encode(tone)
		if err != nil {
			t.Fatal(err)
		}
		packet, err := pipe.ProtectAudio(payload)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, packet)
	}
	return out
}

func waitFor(t *testing.T, within time.Duration, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(within); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", within, what)
		}
	}
}

func mediaSenders(eng *engine) (*videoSender, *appDataSender) {
	eng.mu.Lock()
	defer eng.mu.Unlock()
	return eng.calls["CID"].videoTx, eng.calls["CID"].appDataTx
}

var testIDR = []byte{0, 0, 0, 1, 0x65, 1, 2, 3}

func TestRingingInboundCallSendsNoMediaUntilAnswer(t *testing.T) {
	eng, call, _ := testEngineWithIncomingCall()
	signaling := &stanzas{}
	eng.sendCallNode = signaling.send
	eng.calls["CID"].localVideo = true // gives the video sender something to hold
	source, sink := &countingSource{}, &countingSink{}
	call.Play(source)
	call.Receive(sink)
	link := startFakeMedia(t, eng)
	waitFor(t, time.Second, "the media senders", func() bool {
		v, a := mediaSenders(eng)
		return v != nil && a != nil
	})

	for _, packet := range peerAudio(t, 4) {
		link.in <- packet
	}
	video, appData := mediaSenders(eng)
	video.send(testIDR, 0)
	if err := call.SendReaction("👍"); !errors.Is(err, errMediaHeld) {
		t.Errorf("reaction while ringing: %v, want %v", err, errMediaHeld)
	}
	// Long enough for two keepalives and one RTCP report tick.
	time.Sleep(2200 * time.Millisecond)
	if n := link.media(); n != 0 {
		t.Fatalf("%d media packets left while ringing", n)
	}
	if n := link.count(relay.RelayPacketStun); n < 5 { // consent ping + 2×(allocate + ping)
		t.Fatalf("only %d STUN packets while ringing", n)
	}
	if n := source.count(); n != 0 {
		t.Fatalf("the player was consumed while ringing: %d reads", n)
	}
	if sink.count() == 0 {
		t.Fatal("inbound audio did not reach the sink while ringing")
	}
	if call.State() != CallPhaseRinging {
		t.Fatalf("phase %v, want ringing", call.State())
	}
	video.mu.Lock()
	keyframePending := video.keyframeRequired
	video.mu.Unlock()
	if !keyframePending {
		t.Error("the held access unit used up the pending keyframe")
	}

	answered := time.Now()
	if err := call.Answer(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 500*time.Millisecond, "the first RTP after Answer", func() bool { return link.count(relay.RelayPacketRtp) > 0 })
	t.Logf("first RTP %v after Answer", time.Since(answered).Round(time.Millisecond))
	waitFor(t, time.Second, "the player to be read", func() bool { return source.count() > 0 })
	waitFor(t, 2500*time.Millisecond, "an RTCP report", func() bool { return link.count(relay.RelayPacketRtcp) > 0 })
	before := link.count(relay.RelayPacketRtp)
	video.send(testIDR, 0)
	if err := appData.sendReaction("👍"); err != nil {
		t.Errorf("reaction after Answer: %v", err)
	}
	if got := link.count(relay.RelayPacketRtp); got < before+1+appDataRetransmitCount {
		t.Errorf("video and reaction did not go out: %d RTP, was %d", got, before)
	}
}

// The per-sender checks keep state untouched; this is the net under them.
func TestFanoutRefusesEverythingButSTUNWhileHeld(t *testing.T) {
	link := newFakeRelay()
	f := newRelayFanout([]relayLink{link}, [][]byte{nil}, []string{"fake"})
	defer f.Close()
	held := true
	f.hold = func() bool { return held }
	ping := stun.BuildWhatsappPing([12]byte{})
	rtpPacket := []byte{0x80, 0x78, 0, 1, 0, 0, 0, 0, 0, 0, 0, 1}
	rtcpPacket := []byte{0x81, 206, 0, 2, 0, 0, 0, 1}
	for _, send := range []func([]byte) (int, error){f.Send, f.PrimarySend} {
		for _, packet := range [][]byte{rtpPacket, rtcpPacket, {0x80}} {
			if _, err := send(packet); !errors.Is(err, errMediaHeld) {
				t.Errorf("packet %x: %v", packet, err)
			}
		}
		if _, err := send(ping[:]); err != nil {
			t.Errorf("STUN refused: %v", err)
		}
	}
	if link.media() != 0 {
		t.Fatal("media reached the relay")
	}
	held = false
	if _, err := f.Send(rtpPacket); err != nil || link.media() != 1 {
		t.Fatalf("after the release: %v", err)
	}
}

func TestOnlyUnansweredInboundDirectCallsAreHeld(t *testing.T) {
	call := &Call{}
	for _, c := range []struct {
		name           string
		inbound, group bool
		want           bool
	}{
		{"inbound 1:1", true, false, true},
		{"outbound 1:1", false, false, false},
		{"inbound group", true, true, false},
		{"outbound group", false, true, false},
	} {
		if got := mediaHold(call, c.inbound, c.group)(); got != c.want {
			t.Errorf("%s: held=%v", c.name, got)
		}
	}
	call.answerCalled.Store(true)
	if mediaHold(call, true, false)() {
		t.Error("still held after Answer")
	}
}

func TestOutboundCallMediaIsUnchanged(t *testing.T) {
	eng, call := testEngineWithOutgoingCall()
	source := &countingSource{}
	call.Play(source)
	link := startFakeMedia(t, eng)
	// No Answer on an outbound call: audio and reports flow from the start.
	waitFor(t, 500*time.Millisecond, "outbound RTP", func() bool { return link.count(relay.RelayPacketRtp) > 2 })
	waitFor(t, 2500*time.Millisecond, "outbound RTCP", func() bool { return link.count(relay.RelayPacketRtcp) > 0 })
	if source.count() == 0 {
		t.Fatal("the player was not read")
	}
}

// A relay that has nothing more to say must not keep the media loop, and its
// connections, alive after the call ended.
func TestEndingTheCallClosesTheRelayLinks(t *testing.T) {
	for name, end := range map[string]func(*engine, *Call) error{
		"hangup":    func(_ *engine, call *Call) error { return call.Hangup() },
		"peer ends": func(eng *engine, _ *Call) error { eng.onTerminate("CID", "timeout"); return nil },
	} {
		t.Run(name, func(t *testing.T) {
			eng, call, _ := testEngineWithIncomingCall()
			eng.sendCallNode = (&stanzas{}).send
			link := startFakeMedia(t, eng)
			waitFor(t, time.Second, "the media senders", func() bool {
				v, a := mediaSenders(eng)
				return v != nil && a != nil
			})
			if err := end(eng, call); err != nil {
				t.Fatal(err)
			}
			select {
			case <-link.closed:
			case <-time.After(time.Second):
				t.Fatal("the relay link stayed open after the call ended")
			}
		})
	}
}

func setAcceptMuteTimeout(t *testing.T, d time.Duration) {
	old := acceptMuteTimeout
	acceptMuteTimeout = d
	t.Cleanup(func() { acceptMuteTimeout = old })
}

func muteV2() *waBinary.Node {
	return &waBinary.Node{
		Tag:   "call",
		Attrs: waBinary.Attrs{"from": peerJID(), "id": "N1"},
		Content: []waBinary.Node{{Tag: "mute_v2", Attrs: waBinary.Attrs{
			"call-id": "CID", "call-creator": creatorJID(), "mute-state": "0",
		}}},
	}
}

func answeringEngine(t *testing.T, timeout time.Duration) (*engine, *Call, *stanzas) {
	t.Helper()
	setAcceptMuteTimeout(t, timeout)
	eng, call, _ := testEngineWithIncomingCall()
	sent := &stanzas{}
	eng.sendCallNode = sent.send
	return eng, call, sent
}

func accepts(s *stanzas) int {
	n := 0
	for _, tag := range s.all() {
		if tag == "accept" {
			n++
		}
	}
	return n
}

func TestAcceptWaitsThreeSecondsForMute(t *testing.T) {
	if acceptMuteTimeout != 3*time.Second {
		t.Fatalf("acceptMuteTimeout = %v", acceptMuteTimeout)
	}
}

func TestAcceptIsSentExactlyOnce(t *testing.T) {
	const timeout = 200 * time.Millisecond
	for _, c := range []struct {
		name string
		run  func(t *testing.T, eng *engine, call *Call, sent *stanzas)
	}{
		{"mute_v2 before Answer", func(t *testing.T, eng *engine, call *Call, sent *stanzas) {
			eng.onCallRaw(muteV2())
			if accepts(sent) != 0 {
				t.Fatal("accepted while ringing")
			}
			mustAnswer(t, call)
			if accepts(sent) != 1 {
				t.Fatal("no immediate accept")
			}
		}},
		{"mute_v2 after Answer", func(t *testing.T, eng *engine, call *Call, sent *stanzas) {
			mustAnswer(t, call)
			if accepts(sent) != 0 {
				t.Fatal("accepted before mute_v2")
			}
			eng.onCallRaw(muteV2())
			if accepts(sent) != 1 {
				t.Fatal("mute_v2 did not trigger the accept")
			}
		}},
		{"no mute_v2", func(t *testing.T, _ *engine, call *Call, sent *stanzas) {
			start := time.Now()
			mustAnswer(t, call)
			waitFor(t, 2*time.Second, "the accept", func() bool { return accepts(sent) == 1 })
			if waited := time.Since(start); waited < timeout {
				t.Fatalf("accepted after %v, before the deadline", waited)
			}
		}},
		{"mute_v2 after the deadline", func(t *testing.T, eng *engine, call *Call, sent *stanzas) {
			mustAnswer(t, call)
			waitFor(t, 2*time.Second, "the accept", func() bool { return accepts(sent) == 1 })
			eng.onCallRaw(muteV2())
		}},
		{"second Answer", func(t *testing.T, eng *engine, call *Call, sent *stanzas) {
			eng.onCallRaw(muteV2())
			mustAnswer(t, call)
			if err := call.Answer(); err == nil {
				t.Fatal("second Answer did not fail")
			}
			eng.onCallRaw(muteV2())
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			eng, call, sent := answeringEngine(t, timeout)
			c.run(t, eng, call, sent)
			time.Sleep(2 * timeout)
			if n := accepts(sent); n != 1 {
				t.Fatalf("%d accepts: %v", n, sent.all())
			}
		})
	}
}

func mustAnswer(t *testing.T, call *Call) {
	t.Helper()
	if err := call.Answer(); err != nil {
		t.Fatal(err)
	}
}

func TestMuteAtTheDeadlineSendsOneAccept(t *testing.T) {
	const timeout = 2 * time.Millisecond
	setAcceptMuteTimeout(t, timeout)
	for i := range 150 {
		eng, call, _ := testEngineWithIncomingCall()
		sent := &stanzas{}
		eng.sendCallNode = sent.send
		mustAnswer(t, call)
		// Spread around the deadline so both sides win sometimes.
		time.Sleep(timeout + time.Duration(i%21-10)*50*time.Microsecond)
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() { eng.onCallRaw(muteV2()) })
		}
		wg.Wait()
		time.Sleep(2 * timeout)
		waitFor(t, time.Second, "an accept", func() bool { return accepts(sent) > 0 })
		if n := accepts(sent); n != 1 {
			t.Fatalf("round %d: %d accepts", i, n)
		}
	}
}

func TestEndingDuringTheDeadlineSendsNoAccept(t *testing.T) {
	const timeout = 150 * time.Millisecond
	for name, c := range map[string]struct {
		end  func(*engine, *Call) error
		want []string
	}{
		"hangup":    {func(_ *engine, call *Call) error { return call.Hangup() }, []string{"terminate"}},
		"reject":    {func(_ *engine, call *Call) error { return call.Reject() }, []string{"reject"}},
		"peer ends": {func(eng *engine, _ *Call) error { eng.onTerminate("CID", "timeout"); return nil }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			eng, call, sent := answeringEngine(t, timeout)
			mustAnswer(t, call)
			m := eng.calls["CID"]
			if err := c.end(eng, call); err != nil {
				t.Fatal(err)
			}
			eng.mu.Lock()
			timer := m.acceptTimer
			eng.mu.Unlock()
			if timer != nil {
				t.Error("the deadline was not cancelled")
			}
			eng.onCallRaw(muteV2())
			time.Sleep(2 * timeout)
			if got := sent.all(); !slices.Equal(got, c.want) {
				t.Fatalf("sent %v, want %v", got, c.want)
			}
		})
	}
}

// An <accept> already going out when the call is ended locally must not be overtaken
// by the terminate or reject.
func TestEndingWaitsForAnAcceptInFlight(t *testing.T) {
	for name, c := range map[string]struct {
		end  func(*Call) error
		want string
	}{
		"hangup": {(*Call).Hangup, "terminate"},
		"reject": {(*Call).Reject, "reject"},
	} {
		t.Run(name, func(t *testing.T) {
			eng, call, sent := answeringEngine(t, time.Millisecond)
			inFlight, release := make(chan struct{}), make(chan struct{})
			eng.sendCallNode = func(ctx context.Context, node waBinary.Node) error {
				if callChildTag(node) == "accept" {
					close(inFlight)
					<-release
				}
				return sent.send(ctx, node)
			}
			mustAnswer(t, call)
			select {
			case <-inFlight:
			case <-time.After(2 * time.Second):
				t.Fatal("no accept after the deadline")
			}
			ended := make(chan error, 1)
			go func() { ended <- c.end(call) }()
			waitFor(t, time.Second, "the call to end", func() bool { return call.State() == CallPhaseEnded })
			time.Sleep(50 * time.Millisecond)
			if got := sent.all(); len(got) != 0 {
				t.Errorf("sent %v while the accept was in flight", got)
			}
			close(release)
			if err := <-ended; err != nil {
				t.Fatal(err)
			}
			if got, want := sent.all(), []string{"accept", c.want}; !slices.Equal(got, want) {
				t.Fatalf("sent %v, want %v", got, want)
			}
		})
	}
}
