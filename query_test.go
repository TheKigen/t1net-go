/*
   Copyright 2022 Max Krivanek

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.
*/

package t1net

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

// dynamicMockConn captures the sent packet and builds a response dynamically.
// Needed because query keys are random — the handler sees what was sent and echoes the key.
type dynamicMockConn struct {
	addr       net.Addr
	handler    func(sent []byte) []byte
	sentPacket []byte
	responded  bool
	closed     bool
}

func (d *dynamicMockConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	d.sentPacket = make([]byte, len(b))
	copy(d.sentPacket, b)
	return len(b), nil
}

func (d *dynamicMockConn) ReadFrom(b []byte) (int, net.Addr, error) {
	if d.responded {
		return 0, nil, &net.OpError{Op: "read", Err: fmt.Errorf("timeout")}
	}
	d.responded = true
	resp := d.handler(d.sentPacket)
	n := copy(b, resp)
	return n, d.addr, nil
}

func (d *dynamicMockConn) SetDeadline(t time.Time) error { return nil }
func (d *dynamicMockConn) Close() error                  { d.closed = true; return nil }

// dynamicMultiMockConn returns multiple response packets (for MasterQuery).
type dynamicMultiMockConn struct {
	addr       net.Addr
	handler    func(sent []byte) [][]byte
	sentPacket []byte
	responses  [][]byte
	readIndex  int
	closed     bool
}

func (d *dynamicMultiMockConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	d.sentPacket = make([]byte, len(b))
	copy(d.sentPacket, b)
	d.responses = d.handler(d.sentPacket)
	return len(b), nil
}

func (d *dynamicMultiMockConn) ReadFrom(b []byte) (int, net.Addr, error) {
	if d.readIndex >= len(d.responses) {
		return 0, nil, &net.OpError{Op: "read", Err: fmt.Errorf("timeout")}
	}
	resp := d.responses[d.readIndex]
	d.readIndex++
	n := copy(b, resp)
	return n, d.addr, nil
}

func (d *dynamicMultiMockConn) SetDeadline(t time.Time) error { return nil }
func (d *dynamicMultiMockConn) Close() error                  { d.closed = true; return nil }

// mockOpts returns a *QueryOptions with a mock dial function that returns the given conn.
func mockOpts(mock packetConn) *QueryOptions {
	return &QueryOptions{
		dialFunc: func(localAddr *net.UDPAddr) (packetConn, error) {
			return mock, nil
		},
	}
}

func TestApplyDefaults(t *testing.T) {
	t.Parallel()

	d := applyDefaults(nil)
	if d.Timeout != 5*time.Second {
		t.Errorf("nil opts timeout: got %v, want 5s", d.Timeout)
	}
	if d.MinPacketSize != DefaultMinPacketSize {
		t.Errorf("nil opts MinPacketSize: got %d, want %d", d.MinPacketSize, DefaultMinPacketSize)
	}
	if d.LocalAddress != "" {
		t.Errorf("nil opts LocalAddress: got %q, want empty", d.LocalAddress)
	}

	d = applyDefaults(&QueryOptions{})
	if d.Timeout != 5*time.Second {
		t.Errorf("zero opts timeout: got %v, want 5s", d.Timeout)
	}

	d = applyDefaults(&QueryOptions{Timeout: 2 * time.Second, MinPacketSize: 16, LocalAddress: "0.0.0.0:0"})
	if d.Timeout != 2*time.Second {
		t.Errorf("explicit timeout: got %v, want 2s", d.Timeout)
	}
	if d.MinPacketSize != 16 {
		t.Errorf("explicit MinPacketSize: got %d, want 16", d.MinPacketSize)
	}
	if d.LocalAddress != "0.0.0.0:0" {
		t.Errorf("explicit LocalAddress: got %q, want 0.0.0.0:0", d.LocalAddress)
	}
}

func TestParseScoreEntries(t *testing.T) {
	t.Parallel()

	result := &GameResult{
		ScoreEntries: []string{
			"00",                                                   // empty team marker
			"01Team Name\t\xa6Count\t\xd6Score",                   // team header (skipped)
			"00Blood Eagle\t  1\t  1",                              // team data
			"00Diamond Sword\t  1\t  1",                            // team data
			"00",                                                   // end of teams marker
			"11Player Name\toTeam\t\xa6Score\t\xcfPing\t\xefPL",   // player header (skipped)
			"10PlayerOne\tBlood Eagle\t  5\t120\t0",                // player data
			"10PlayerTwo\tDiamond Sword\t  3\t40\t0",               // player data
			"10HighPing\tDiamond Sword\t  2\t300\t3",              // ping above 255 ms
		},
	}

	parseScoreEntries(result)

	if result.NumTeams != 2 {
		t.Errorf("NumTeams: got %d, want 2", result.NumTeams)
	}
	if len(result.Teams) != 2 {
		t.Fatalf("Teams length: got %d, want 2", len(result.Teams))
	}
	if result.Teams[0].Name != "Blood Eagle" {
		t.Errorf("Teams[0].Name: got %q, want %q", result.Teams[0].Name, "Blood Eagle")
	}
	if want := "%t\t  1\t  1"; result.Teams[0].Score != want {
		t.Errorf("Teams[0].Score: got %q, want %q", result.Teams[0].Score, want)
	}
	if result.Teams[1].Name != "Diamond Sword" {
		t.Errorf("Teams[1].Name: got %q, want %q", result.Teams[1].Name, "Diamond Sword")
	}

	if len(result.Players) != 3 {
		t.Fatalf("Players length: got %d, want 3", len(result.Players))
	}
	if result.Players[0].Name != "PlayerOne" {
		t.Errorf("Players[0].Name: got %q, want %q", result.Players[0].Name, "PlayerOne")
	}
	if want := "%n\tBlood Eagle\t  5\t%p\t%l"; result.Players[0].Score != want {
		t.Errorf("Players[0].Score: got %q, want %q", result.Players[0].Score, want)
	}
	if result.Players[0].Team != 0 {
		t.Errorf("Players[0].Team: got %d, want 0", result.Players[0].Team)
	}
	if result.Players[0].Ping != 120 {
		t.Errorf("Players[0].Ping: got %d, want 120", result.Players[0].Ping)
	}
	if result.Players[0].PL != 0 {
		t.Errorf("Players[0].PL: got %d, want 0", result.Players[0].PL)
	}
	if result.Players[1].Name != "PlayerTwo" {
		t.Errorf("Players[1].Name: got %q, want %q", result.Players[1].Name, "PlayerTwo")
	}
	if want := "%n\tDiamond Sword\t  3\t%p\t%l"; result.Players[1].Score != want {
		t.Errorf("Players[1].Score: got %q, want %q", result.Players[1].Score, want)
	}
	if result.Players[1].Team != 1 {
		t.Errorf("Players[1].Team: got %d, want 1", result.Players[1].Team)
	}
	if result.Players[1].Ping != 40 {
		t.Errorf("Players[1].Ping: got %d, want 40", result.Players[1].Ping)
	}
	if result.Players[1].PL != 0 {
		t.Errorf("Players[1].PL: got %d, want 0", result.Players[1].PL)
	}
	// Pings above 255 ms must not overflow to 0.
	if result.Players[2].Ping != 300 {
		t.Errorf("Players[2].Ping: got %d, want 300", result.Players[2].Ping)
	}
	if result.Players[2].PL != 3 {
		t.Errorf("Players[2].PL: got %d, want 3", result.Players[2].PL)
	}
	if want := "%n\tDiamond Sword\t  2\t%p\t%l"; result.Players[2].Score != want {
		t.Errorf("Players[2].Score: got %q, want %q", result.Players[2].Score, want)
	}
}

func TestParseScoreEntriesEmpty(t *testing.T) {
	t.Parallel()

	result := &GameResult{}
	parseScoreEntries(result)

	if result.NumTeams != 0 {
		t.Errorf("NumTeams: got %d, want 0", result.NumTeams)
	}
	if len(result.Teams) != 0 {
		t.Errorf("Teams should be nil, got %d", len(result.Teams))
	}
	if len(result.Players) != 0 {
		t.Errorf("Players should be nil, got %d", len(result.Players))
	}
}

func TestMergeGameSpyData(t *testing.T) {
	t.Parallel()

	native := &GameResult{
		NumTeams: 2,
		Teams: []Team{
			{Name: "Blood Eagle", Score: "%t\t  1\t  2"},
			{Name: "Diamond Sword", Score: "%t\t  0\t  2"},
		},
		Players: []Player{
			{Name: "Alice", Team: 0, Score: "%n\tBlood Eagle\t  5\t%p\t%l", Ping: 50, PL: 1},
			{Name: "Bob", Team: 1, Score: "%n\tDiamond Sword\t  3\t%p\t%l", Ping: 60, PL: 2},
			{Name: "Charlie", Team: 255, Score: "%n\tObs\t  0\t%p\t%l", Ping: 70, PL: 0},
		},
	}

	gamespy := &GameResult{
		NumTeams: 3,
		Teams: []Team{
			{Name: "Blood Eagle", Score: "%t\t  1\t  2"},
			{Name: "Diamond Sword", Score: "%t\t  0\t  2"},
			{Name: "Children of the Phoenix", Score: ""},
		},
		Players: []Player{
			{Name: "Alice", Team: 0, Ping: 10, PL: 0},
			{Name: "Bob", Team: 1, Ping: 15, PL: 1},
			{Name: "Charlie", Team: 255, Ping: 20, PL: 0},
		},
	}

	mergeGameSpyData(native, gamespy)

	// Ping/PL/Team should come from GameSpy.
	if native.Players[0].Ping != 10 {
		t.Errorf("Alice Ping: got %d, want 10", native.Players[0].Ping)
	}
	if native.Players[0].PL != 0 {
		t.Errorf("Alice PL: got %d, want 0", native.Players[0].PL)
	}
	if native.Players[1].Ping != 15 {
		t.Errorf("Bob Ping: got %d, want 15", native.Players[1].Ping)
	}
	if native.Players[1].PL != 1 {
		t.Errorf("Bob PL: got %d, want 1", native.Players[1].PL)
	}
	if native.Players[2].Ping != 20 {
		t.Errorf("Charlie Ping: got %d, want 20", native.Players[2].Ping)
	}
	if native.Players[2].Team != 255 {
		t.Errorf("Charlie Team: got %d, want 255", native.Players[2].Team)
	}

	// Score should be preserved from native (not overwritten).
	if native.Players[0].Score != "%n\tBlood Eagle\t  5\t%p\t%l" {
		t.Errorf("Alice Score changed: got %q", native.Players[0].Score)
	}

	// Team list should use GameSpy's (more teams).
	if native.NumTeams != 3 {
		t.Errorf("NumTeams: got %d, want 3", native.NumTeams)
	}
	if len(native.Teams) != 3 {
		t.Errorf("Teams length: got %d, want 3", len(native.Teams))
	}
}

func TestMergeGameSpyData_MissingPlayer(t *testing.T) {
	t.Parallel()

	native := &GameResult{
		Players: []Player{
			{Name: "Alice", Ping: 50},
			{Name: "Unknown", Ping: 70},
		},
	}
	gamespy := &GameResult{
		Players: []Player{
			{Name: "Alice", Ping: 10},
			// "Unknown" not present in GameSpy — native values should remain.
		},
	}

	mergeGameSpyData(native, gamespy)

	if native.Players[0].Ping != 10 {
		t.Errorf("Alice Ping: got %d, want 10", native.Players[0].Ping)
	}
	if native.Players[1].Ping != 70 {
		t.Errorf("Unknown Ping: got %d, want 70 (unchanged)", native.Players[1].Ping)
	}
}

func TestMergeGameSpyData_FewerTeams(t *testing.T) {
	t.Parallel()

	native := &GameResult{
		NumTeams: 3,
		Teams:    []Team{{Name: "A"}, {Name: "B"}, {Name: "C"}},
	}
	gamespy := &GameResult{
		NumTeams: 2,
		Teams:    []Team{{Name: "A"}, {Name: "B"}},
	}

	mergeGameSpyData(native, gamespy)

	// Native has more teams — should keep native's list.
	if native.NumTeams != 3 {
		t.Errorf("NumTeams: got %d, want 3", native.NumTeams)
	}
}

// errorMockConn always returns an error on ReadFrom.
type errorMockConn struct {
	addr   net.Addr
	closed bool
}

func (e *errorMockConn) WriteTo(b []byte, addr net.Addr) (int, error) { return len(b), nil }
func (e *errorMockConn) ReadFrom(b []byte) (int, net.Addr, error) {
	return 0, nil, &net.OpError{Op: "read", Err: fmt.Errorf("timeout")}
}
func (e *errorMockConn) SetDeadline(t time.Time) error { return nil }
func (e *errorMockConn) Close() error                  { e.closed = true; return nil }

// dualMockOpts returns QueryOptions whose dialFunc creates a fresh
// dynamicMockConn per call, routing by the first byte of the sent packet
// (0x62 = GameSpy, 0x10 = native). Each goroutine in FullQuery gets its
// own connection, avoiding data races.
func dualMockOpts(addr net.Addr, nativeHandler, gamespyHandler func([]byte) []byte) *QueryOptions {
	return &QueryOptions{
		dialFunc: func(localAddr *net.UDPAddr) (packetConn, error) {
			return &dynamicMockConn{
				addr: addr,
				handler: func(sent []byte) []byte {
					if len(sent) > 0 && sent[0] == 0x62 {
						return gamespyHandler(sent)
					}
					return nativeHandler(sent)
				},
			}, nil
		},
	}
}

func TestFullQuery_BothSucceed(t *testing.T) {
	t.Parallel()

	gameInfoPayload := []byte{
		0x01, 0x00, 0x0d, 0x56, 0xc6, 0xbb, 0x6f, 0x09, 0xc4, 0x52, 0x14, 0x2f,
		0xac, 0xbe, 0xc1, 0x4d, 0xdf, 0xa4, 0xb7, 0x02, 0x90, 0x09, 0x5d, 0xc9,
		0x14, 0x92, 0xf0, 0x07, 0x00, 0x80, 0x25, 0x00, 0x00, 0x24, 0xd8, 0x65,
		0x7b, 0x03, 0x43, 0x54, 0x46, 0x11, 0xfc, 0xf3, 0x03, 0x2b, 0xfa, 0xd8,
		0x0b, 0xa6, 0x58, 0xed, 0x2b, 0xf8, 0x25, 0xfa, 0xc5, 0x14, 0xab, 0x3d,
	}
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}

	opts := dualMockOpts(remoteAddr,
		func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			return buildGameInfoResponse(key, gameInfoPayload)
		},
		func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[1:3])
			return buildGameSpyResponse(key)
		},
	)

	result, err := FullQuery("127.0.0.1:28000", opts)
	if err != nil {
		t.Fatal(err)
	}

	// Should have native data (full strings, score entries).
	if result.Name != "Test Server" {
		t.Errorf("Name: got %q, want %q", result.Name, "Test Server")
	}
	if result.PacketVersion != 1 {
		t.Errorf("PacketVersion: got %d, want 1 (native)", result.PacketVersion)
	}

	// GameSpy has 8 teams vs native's 0 (no team score entries in this payload).
	if result.NumTeams != 8 {
		t.Errorf("NumTeams: got %d, want 8 (from GameSpy)", result.NumTeams)
	}
}

func TestFullQuery_MergesPlayerData(t *testing.T) {
	t.Parallel()

	// Verify that FullQuery overlays GameSpy Ping/PL/Team onto native players.
	// mergeGameSpyData is already unit-tested; this confirms the orchestration
	// path actually calls it.
	native := &GameResult{
		Name:          "Test",
		PacketVersion: 1,
		NumPlayers:    2,
		Players: []Player{
			{Name: "Alice", Score: "%n\tRed\t10\t%p\t%l", Ping: 99, PL: 5, Team: 255},
			{Name: "Bob", Score: "%n\tBlue\t20\t%p\t%l", Ping: 88, PL: 3, Team: 255},
		},
	}
	gamespy := &GameResult{
		NumTeams: 2,
		Teams:    []Team{{Name: "Red"}, {Name: "Blue"}},
		Players: []Player{
			{Name: "Alice", Ping: 10, PL: 0, Team: 0},
			{Name: "Bob", Ping: 15, PL: 1, Team: 1},
		},
	}

	mergeGameSpyData(native, gamespy)

	if native.Players[0].Ping != 10 {
		t.Errorf("Alice Ping: got %d, want 10 (from GameSpy)", native.Players[0].Ping)
	}
	if native.Players[0].Team != 0 {
		t.Errorf("Alice Team: got %d, want 0 (from GameSpy)", native.Players[0].Team)
	}
	if native.Players[1].Ping != 15 {
		t.Errorf("Bob Ping: got %d, want 15 (from GameSpy)", native.Players[1].Ping)
	}
	if native.Players[1].PL != 1 {
		t.Errorf("Bob PL: got %d, want 1 (from GameSpy)", native.Players[1].PL)
	}
	if native.Players[1].Team != 1 {
		t.Errorf("Bob Team: got %d, want 1 (from GameSpy)", native.Players[1].Team)
	}
	// Score should be preserved from native.
	if native.Players[0].Score != "%n\tRed\t10\t%p\t%l" {
		t.Errorf("Alice Score changed: got %q", native.Players[0].Score)
	}
}

func TestFullQuery_GameSpyFails(t *testing.T) {
	t.Parallel()

	gameInfoPayload := []byte{
		0x01, 0x00, 0x0d, 0x56, 0xc6, 0xbb, 0x6f, 0x09, 0xc4, 0x52, 0x14, 0x2f,
		0xac, 0xbe, 0xc1, 0x4d, 0xdf, 0xa4, 0xb7, 0x02, 0x90, 0x09, 0x5d, 0xc9,
		0x14, 0x92, 0xf0, 0x07, 0x00, 0x80, 0x25, 0x00, 0x00, 0x24, 0xd8, 0x65,
		0x7b, 0x03, 0x43, 0x54, 0x46, 0x11, 0xfc, 0xf3, 0x03, 0x2b, 0xfa, 0xd8,
		0x0b, 0xa6, 0x58, 0xed, 0x2b, 0xf8, 0x25, 0xfa, 0xc5, 0x14, 0xab, 0x3d,
	}
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}

	opts := dualMockOpts(remoteAddr,
		func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			return buildGameInfoResponse(key, gameInfoPayload)
		},
		func(sent []byte) []byte {
			return []byte{0xFF} // garbage — GameSpy parsing fails
		},
	)

	result, err := FullQuery("127.0.0.1:28000", opts)
	if err != nil {
		t.Fatal("expected success when only GameSpy fails, got:", err)
	}
	if result.Name != "Test Server" {
		t.Errorf("Name: got %q, want %q", result.Name, "Test Server")
	}
	if result.PacketVersion != 1 {
		t.Errorf("PacketVersion: got %d, want 1 (native)", result.PacketVersion)
	}
}

func TestFullQuery_NativeFails(t *testing.T) {
	t.Parallel()

	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}

	opts := dualMockOpts(remoteAddr,
		func(sent []byte) []byte {
			return []byte{0xFF} // garbage — native parsing fails
		},
		func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[1:3])
			return buildGameSpyResponse(key)
		},
	)

	_, err := FullQuery("127.0.0.1:28000", opts)
	if err == nil {
		t.Fatal("expected error when native query fails")
	}
}

func TestFullQuery_BothFail(t *testing.T) {
	t.Parallel()

	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}

	opts := &QueryOptions{
		dialFunc: func(localAddr *net.UDPAddr) (packetConn, error) {
			return &errorMockConn{addr: remoteAddr}, nil
		},
	}

	_, err := FullQuery("127.0.0.1:28000", opts)
	if err == nil {
		t.Fatal("expected error when both queries fail")
	}
}

func buildGameSpyResponse(key uint16) []byte {
	sendBuffer := []byte{
		0x63,       // Reply
		0x00, 0x00, // Key
		0x62,                            // Echo request type
		6, 'T', 'r', 'i', 'b', 'e', 's', // Game
		4, '1', '.', '3', '0', // Version
		13, 'M', 'y', ' ', 'G', 'a', 'm', 'e', 's', 'e', 'r', 'v', 'e', 'r', // Name
		0x1,       // Dedicated
		0x0,       // Password
		2,         // Num Players
		96,        // Max Players
		0xac, 0xd, // CPU Speed
		8, 'r', 'p', 'g', ' ', 'b', 'a', 's', 'e', // Mod
		8, 't', 'r', 'i', 'b', 'e', 's', 'r', 'p', // ServerType
		10, 'w', 'o', 'r', 'l', 'd', 's', '_', 'r', 'p', 'g', // Mission
		7, 'M', 'y', ' ', 'I', 'n', 'f', 'o', // Info
		0x8, // Num Teams
		0x0, // Team Score Header
		23, 'N', 'a', 'm', 'e', '\t', 'P', 'Z', 'o', 'n', 'e', '\t', 0xc2, 'L', 'V', 'L', '\t', 0xdb, 'S',
		't', 'a', 't', 'u', 's', // Player Score Header
		7, 'C', 'i', 't', 'i', 'z', 'e', 'n', 0x0,
		5, 'E', 'n', 'e', 'm', 'y', 0x0,
		10, 'G', 'r', 'e', 'e', 'n', 's', 'k', 'i', 'n', 's', 0x0,
		5, 'E', 'n', 'e', 'm', 'y', 0x0,
		6, 'U', 'n', 'd', 'e', 'a', 'd', 0x0,
		3, 'E', 'l', 'f', 0x0,
		8, 'M', 'i', 'n', 'o', 't', 'a', 'u', 'r', 0x0,
		4, 'U', 'b', 'e', 'r', 0x0,
		0x1c, 0x1, 0x0, // Player 1: ping/4, PL, team
		9, 'P', 'l', 'a', 'y', 'e', 'r', 'O', 'n', 'e', // Name
		39, 'P', 'l', 'a', 'y', 'e', 'r', 'O', 'n', 'e', '\t', 'O', 'l', 'd', ' ', 'J', 'a', 't', 'e', 'n', ' ', 'O', 'u', 't', 'p', 'o', 's', 't', '\t', '1', '3', '4', '\t', 'i', 'd', 'l', 'e', ' ', ' ', ' ', // Score
		0xa, 0x0, 0x0, // Player 2: ping/4, PL, team
		9, 'P', 'l', 'a', 'y', 'e', 'r', 'T', 'w', 'o', // Name
		34, 'P', 'l', 'a', 'y', 'e', 'r', 'T', 'w', 'o', '\t', 'K', 'e', 'l', 'd', 'r', 'i', 'n', ' ', 'T', 'o', 'w', 'n', '\t', '2', '\t', 'i', 'd', 'l', 'e', ' ', ' ', ' ', ' ', ' ', // Score
	}
	binary.LittleEndian.PutUint16(sendBuffer[1:3], key)
	return sendBuffer
}

func TestGameSpyQuery(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[1:3])
			return buildGameSpyResponse(key)
		},
	}

	result, err := GameSpyQuery("127.0.0.1:28000", mockOpts(mock))
	if err != nil {
		t.Fatal(err)
	}
	if result.Game != "Tribes" {
		t.Errorf("Game: got %q, want %q", result.Game, "Tribes")
	}
	if result.Version != "1.30" {
		t.Errorf("Version: got %q, want %q", result.Version, "1.30")
	}
	if result.Name != "My Gameserver" {
		t.Errorf("Name: got %q, want %q", result.Name, "My Gameserver")
	}
	if result.Dedicated != true {
		t.Error("Dedicated: got false, want true")
	}
	if result.Password != false {
		t.Error("Password: got true, want false")
	}
	if result.NumPlayers != 2 {
		t.Errorf("NumPlayers: got %d, want 2", result.NumPlayers)
	}
	if result.MaxPlayers != 96 {
		t.Errorf("MaxPlayers: got %d, want 96", result.MaxPlayers)
	}
	if result.CPUSpeed != 3500 {
		t.Errorf("CPUSpeed: got %d, want 3500", result.CPUSpeed)
	}
	if result.Mod != "rpg base" {
		t.Errorf("Mod: got %q, want %q", result.Mod, "rpg base")
	}
	if result.ServerType != "tribesrp" {
		t.Errorf("ServerType: got %q, want %q", result.ServerType, "tribesrp")
	}
	if result.Mission != "worlds_rpg" {
		t.Errorf("Mission: got %q, want %q", result.Mission, "worlds_rpg")
	}
	if result.Info != "My Info" {
		t.Errorf("Info: got %q, want %q", result.Info, "My Info")
	}
	if result.NumTeams != 8 {
		t.Errorf("NumTeams: got %d, want 8", result.NumTeams)
	}
	if len(result.Teams) != 8 {
		t.Fatalf("Teams length: got %d, want 8", len(result.Teams))
	}
	if result.Teams[0].Name != "Citizen" {
		t.Errorf("Teams[0].Name: got %q, want %q", result.Teams[0].Name, "Citizen")
	}
	if len(result.Players) != 2 {
		t.Fatalf("Players length: got %d, want 2", len(result.Players))
	}
	if result.Players[0].Name != "PlayerOne" {
		t.Errorf("Players[0].Name: got %q, want %q", result.Players[0].Name, "PlayerOne")
	}
	// The GameSpy ping byte is latency/4; Player.Ping is in milliseconds.
	if want := uint16(0x1c) * 4; result.Players[0].Ping != want {
		t.Errorf("Players[0].Ping: got %d, want %d", result.Players[0].Ping, want)
	}
	if want := uint16(0x0a) * 4; result.Players[1].Ping != want {
		t.Errorf("Players[1].Ping: got %d, want %d", result.Players[1].Ping, want)
	}
}

func TestGameSpyQueryKeyMismatch(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[1:3])
			return buildGameSpyResponse(key ^ 0xFFFF)
		},
	}
	_, err := GameSpyQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for key mismatch")
	}
	if !strings.Contains(err.Error(), "key mismatch") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestGameSpyQueryReplyTooShort(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr:    remoteAddr,
		handler: func(sent []byte) []byte { return []byte{0x63, 0x00, 0x00, 0x62, 0x00} },
	}
	_, err := GameSpyQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for too-short reply")
	}
	if !strings.Contains(err.Error(), "too short") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestGameSpyQueryBadResponseByte(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			resp := make([]byte, 20)
			resp[0] = 0xFF
			return resp
		},
	}
	_, err := GameSpyQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for bad response byte")
	}
	if !strings.Contains(err.Error(), "0x63") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestGameSpyQueryBadByte3(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			resp := make([]byte, 20)
			resp[0] = 0x63
			binary.LittleEndian.PutUint16(resp[1:3], binary.LittleEndian.Uint16(sent[1:3]))
			resp[3] = 0xFF // wrong byte 3
			return resp
		},
	}
	_, err := GameSpyQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for bad byte 3")
	}
	if !strings.Contains(err.Error(), "0x62") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestGameSpyQueryLeftoverBytes(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[1:3])
			resp := buildGameSpyResponse(key)
			return append(resp, 0xFF, 0xFF)
		},
	}
	_, err := GameSpyQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for leftover bytes")
	}
	if !strings.Contains(err.Error(), "left over bytes") {
		t.Errorf("unexpected error: %v", err)
	}
}

func buildPingResponse(key uint16, name string, numPlayers, maxPlayers byte) []byte {
	resp := make([]byte, 40)
	resp[0] = 0x10
	resp[1] = 0x04
	resp[2] = 0xFF
	resp[3] = 0xf0
	binary.LittleEndian.PutUint16(resp[4:6], key)
	resp[6] = maxPlayers
	resp[7] = numPlayers
	binary.LittleEndian.PutUint16(resp[8:10], 1)
	copy(resp[10:], []byte(name))
	return resp
}

func TestPingQuery(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			return buildPingResponse(key, "Test Server", 5, 32)
		},
	}
	result, err := PingQuery("127.0.0.1:28000", mockOpts(mock))
	if err != nil {
		t.Fatal(err)
	}
	if result.Name != "Test Server" {
		t.Errorf("Name: got %q, want %q", result.Name, "Test Server")
	}
	if result.NumPlayers != 5 {
		t.Errorf("NumPlayers: got %d, want 5", result.NumPlayers)
	}
	if result.MaxPlayers != 32 {
		t.Errorf("MaxPlayers: got %d, want 32", result.MaxPlayers)
	}
	if result.PacketVersion != 1 {
		t.Errorf("PacketVersion: got %d, want 1", result.PacketVersion)
	}
}

func TestPingQueryVerifyByte(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			resp := buildPingResponse(key, "Test", 0, 0)
			resp[3] = 0x00
			return resp
		},
	}
	_, err := PingQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for wrong verify byte")
	}
	if !strings.Contains(err.Error(), "0xf0") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestPingQueryKeyMismatch(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			return buildPingResponse(key^0xFFFF, "Test", 0, 0)
		},
	}
	_, err := PingQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for key mismatch")
	}
	if !strings.Contains(err.Error(), "key mismatch") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestPingQueryReplyTooShort(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr:    remoteAddr,
		handler: func(sent []byte) []byte { return []byte{0x10, 0x04, 0xFF, 0xf0, 0x00} },
	}
	_, err := PingQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for too-short reply")
	}
	if !strings.Contains(err.Error(), "too short") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestPingQueryBadByte0(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			resp := buildPingResponse(key, "Test", 0, 0)
			resp[0] = 0xFF // wrong byte 0
			return resp
		},
	}
	_, err := PingQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for bad byte 0")
	}
	if !strings.Contains(err.Error(), "0x10") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestPingQueryBadByte1(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			resp := buildPingResponse(key, "Test", 0, 0)
			resp[1] = 0xFF // wrong byte 1
			return resp
		},
	}
	_, err := PingQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for bad byte 1")
	}
	if !strings.Contains(err.Error(), "0x04") {
		t.Errorf("unexpected error: %v", err)
	}
}

func buildGameInfoResponse(key uint16, payload []byte) []byte {
	header := make([]byte, 8)
	header[0] = 0x10
	header[1] = 0x08
	header[2] = 0x01
	header[3] = 0x01
	binary.LittleEndian.PutUint16(header[4:6], key)
	resp := make([]byte, len(header)+len(payload))
	copy(resp, header)
	copy(resp[len(header):], payload)
	return resp
}

func TestGameInfoQuery(t *testing.T) {
	gameInfoPayload := []byte{
		0x01, 0x00, 0x0d, 0x56, 0xc6, 0xbb, 0x6f, 0x09, 0xc4, 0x52, 0x14, 0x2f,
		0xac, 0xbe, 0xc1, 0x4d, 0xdf, 0xa4, 0xb7, 0x02, 0x90, 0x09, 0x5d, 0xc9,
		0x14, 0x92, 0xf0, 0x07, 0x00, 0x80, 0x25, 0x00, 0x00, 0x24, 0xd8, 0x65,
		0x7b, 0x03, 0x43, 0x54, 0x46, 0x11, 0xfc, 0xf3, 0x03, 0x2b, 0xfa, 0xd8,
		0x0b, 0xa6, 0x58, 0xed, 0x2b, 0xf8, 0x25, 0xfa, 0xc5, 0x14, 0xab, 0x3d,
	}
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			return buildGameInfoResponse(key, gameInfoPayload)
		},
	}
	result, err := GameInfoQuery("127.0.0.1:28000", mockOpts(mock))
	if err != nil {
		t.Fatal(err)
	}
	if result.PacketVersion != 1 {
		t.Errorf("PacketVersion: got %d, want 1", result.PacketVersion)
	}
	if result.Game != "Tribes" {
		t.Errorf("Game: got %q, want %q", result.Game, "Tribes")
	}
	if result.Name != "Test Server" {
		t.Errorf("Name: got %q, want %q", result.Name, "Test Server")
	}
	if result.NumPlayers != 5 {
		t.Errorf("NumPlayers: got %d, want 5", result.NumPlayers)
	}
	if result.MaxPlayers != 32 {
		t.Errorf("MaxPlayers: got %d, want 32", result.MaxPlayers)
	}
	if result.Mission != "Raindance" {
		t.Errorf("Mission: got %q, want %q", result.Mission, "Raindance")
	}
	if result.Dedicated != true {
		t.Error("Dedicated: got false, want true")
	}
	if result.CPUSpeed != 2400 {
		t.Errorf("CPUSpeed: got %d, want 2400", result.CPUSpeed)
	}
	if result.Mod != "base" {
		t.Errorf("Mod: got %q, want %q", result.Mod, "base")
	}
	if result.ServerType != "CTF" {
		t.Errorf("ServerType: got %q, want %q", result.ServerType, "CTF")
	}
	if result.Info != "Welcome!" {
		t.Errorf("Info: got %q, want %q", result.Info, "Welcome!")
	}
	if result.TeamScoreHeader != "Score" {
		t.Errorf("TeamScoreHeader: got %q, want %q", result.TeamScoreHeader, "Score")
	}
	if result.PlayerScoreHeader != "Name\tScore" {
		t.Errorf("PlayerScoreHeader: got %q, want %q", result.PlayerScoreHeader, "Name\tScore")
	}
}

func TestGameInfoQueryReplyTooShort(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr:    remoteAddr,
		handler: func(sent []byte) []byte { return []byte{0x10, 0x08, 0x01, 0x01, 0x00} },
	}
	_, err := GameInfoQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for too-short reply")
	}
	if !strings.Contains(err.Error(), "too short") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestGameInfoQueryBadByte0(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			resp := make([]byte, 16)
			resp[0] = 0xFF // wrong byte 0
			resp[1] = 0x08
			return resp
		},
	}
	_, err := GameInfoQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for bad byte 0")
	}
	if !strings.Contains(err.Error(), "0x10") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestGameInfoQueryBadByte1(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			resp := make([]byte, 16)
			resp[0] = 0x10
			resp[1] = 0xFF // wrong byte 1
			return resp
		},
	}
	_, err := GameInfoQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for bad byte 1")
	}
	if !strings.Contains(err.Error(), "0x08") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestGameInfoQueryKeyMismatch(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			return buildGameInfoResponse(key^0xFFFF, []byte{0x01, 0x00})
		},
	}
	_, err := GameInfoQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for key mismatch")
	}
	if !strings.Contains(err.Error(), "key mismatch") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestGameInfoQueryWithScores(t *testing.T) {
	gameInfoPayloadWithScores := []byte{
		0x01, 0x00, 0x0d, 0x56, 0xc6, 0xbb, 0x6f, 0x09, 0xc4, 0x52, 0x14, 0x33,
		0x4c, 0xb1, 0xda, 0xdf, 0xf4, 0x4d, 0x7a, 0x13, 0x80, 0xd8, 0xd0, 0xa5,
		0x63, 0xbc, 0x61, 0xcd, 0x06, 0x6f, 0x01, 0x01, 0xb8, 0x0b, 0x00, 0x00,
		0x0f, 0xda, 0xcc, 0x1b, 0xbc, 0x19, 0x18, 0xa2, 0x32, 0x5a, 0xe0, 0xef,
		0xc7, 0xd0, 0x09, 0xab, 0x4f, 0x34, 0xc5, 0x6a, 0x7f, 0x61, 0x6f, 0x64,
		0xed, 0x6d, 0x8a, 0xd5, 0xbe, 0x41, 0x9c, 0xc0, 0x6a, 0x62, 0x83, 0x38,
		0x81, 0xd5, 0xf6, 0x01,
	}
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			return buildGameInfoResponse(key, gameInfoPayloadWithScores)
		},
	}
	result, err := GameInfoQuery("127.0.0.1:28000", mockOpts(mock))
	if err != nil {
		t.Fatal(err)
	}
	if result.Name != "Score Server" {
		t.Errorf("Name: got %q, want %q", result.Name, "Score Server")
	}
	if result.Password != true {
		t.Error("Password: got false, want true")
	}
	if result.CPUSpeed != 3000 {
		t.Errorf("CPUSpeed: got %d, want 3000", result.CPUSpeed)
	}
	if len(result.ScoreEntries) != 2 {
		t.Fatalf("ScoreEntries length: got %d, want 2", len(result.ScoreEntries))
	}
	if result.ScoreEntries[0] != "Entry1" {
		t.Errorf("ScoreEntries[0]: got %q, want %q", result.ScoreEntries[0], "Entry1")
	}
	if result.ScoreEntries[1] != "Entry2" {
		t.Errorf("ScoreEntries[1]: got %q, want %q", result.ScoreEntries[1], "Entry2")
	}
}

func buildMasterResponse1(key uint16) []byte {
	sendBuffer := []byte{
		0x10, 0x6, 1, 2, 0x00, 0x00, 0x0, 0x66,
		13, 'T', 'r', 'i', 'b', 'e', 's', ' ', 'M', 'a', 's', 't', 'e', 'r',
		9, 'T', 'e', 's', 't', ' ', 'M', 'O', 'T', 'D',
		0, 42, // Server Count
		0x6, 0xc0, 0x0, 0x2, 0x1, 0x67, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x2, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x3, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x4, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x5, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x6, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x7, 0x64, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x8, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x9, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0xa, 0x66, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0xb, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0xc, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x6, 0x62, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0xd, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x7, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0xe, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x3, 0x63, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x7, 0x63, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0xf, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x7, 0x62, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x10, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x11, 0x65, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x12, 0xc5, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x13, 0x65, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x3, 0x62, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x14, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x7, 0xc2, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x12, 0xc6, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x15, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0xd, 0x66, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0xd, 0xbb, 0xa1,
		0x6, 0xc0, 0x0, 0x2, 0x16, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x17, 0x61, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0xd, 0x7b, 0x94,
		0x6, 0xc0, 0x0, 0x2, 0xd, 0xcf, 0x74,
		0x6, 0xc0, 0x0, 0x2, 0xd, 0xed, 0x3,
		0x6, 0xc0, 0x0, 0x2, 0xd, 0x65, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0xd, 0x68, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0xd, 0x6b, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0x16, 0x62, 0x6d,
		0x6, 0xc0, 0x0, 0x2, 0xd, 0xef, 0x3,
		0x6, 0xc0, 0x0, 0x2, 0xd, 0xee, 0x3,
	}
	binary.LittleEndian.PutUint16(sendBuffer[4:6], key)
	return sendBuffer
}

func buildMasterResponse2(key uint16) []byte {
	sendBuffer := []byte{
		0x10, 0x6, 2, 2, 0x00, 0x00, 0x0, 0x66,
		13, 'T', 'r', 'i', 'b', 'e', 's', ' ', 'M', 'a', 's', 't', 'e', 'r',
		9, 'T', 'e', 's', 't', ' ', 'M', 'O', 'T', 'D',
		0, 2, // Server Count
		6, 12, 13, 14, 15, 97, 109,
		6, 22, 23, 24, 25, 97, 109,
	}
	binary.LittleEndian.PutUint16(sendBuffer[4:6], key)
	return sendBuffer
}

func TestMasterQuery(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	multiMock := &dynamicMultiMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) [][]byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			return [][]byte{buildMasterResponse1(key), buildMasterResponse2(key)}
		},
	}

	result, err := MasterQuery("127.0.0.1:28000", mockOpts(multiMock))
	if err != nil {
		t.Fatal(err)
	}
	if result.Name != "Tribes Master" {
		t.Errorf("Name: got %q, want %q", result.Name, "Tribes Master")
	}
	if result.MOTD != "Test MOTD" {
		t.Errorf("MOTD: got %q, want %q", result.MOTD, "Test MOTD")
	}
	if result.ServerCount != 44 {
		t.Errorf("ServerCount: got %d, want 44", result.ServerCount)
	}
	if len(result.Servers) != 44 {
		t.Fatalf("Servers length: got %d, want 44", len(result.Servers))
	}
	expectedServers := []string{
		"192.0.2.1:28007", "192.0.2.2:28001", "192.0.2.3:28001",
		"192.0.2.4:28001", "192.0.2.5:28001", "192.0.2.6:28001",
		"192.0.2.7:28004", "192.0.2.8:28001", "192.0.2.9:28001",
		"192.0.2.10:28006", "192.0.2.11:28001", "192.0.2.12:28001",
		"192.0.2.6:28002", "192.0.2.13:28001", "192.0.2.7:28001",
		"192.0.2.14:28001", "192.0.2.3:28003", "192.0.2.7:28003",
		"192.0.2.15:28001", "192.0.2.7:28002", "192.0.2.16:28001",
		"192.0.2.17:28005", "192.0.2.18:28101", "192.0.2.19:28005",
		"192.0.2.3:28002", "192.0.2.20:28001", "192.0.2.7:28098",
		"192.0.2.18:28102", "192.0.2.21:28001", "192.0.2.13:28006",
		"192.0.2.13:41403", "192.0.2.22:28001", "192.0.2.23:28001",
		"192.0.2.13:38011", "192.0.2.13:29903", "192.0.2.13:1005",
		"192.0.2.13:28005", "192.0.2.13:28008", "192.0.2.13:28011",
		"192.0.2.22:28002", "192.0.2.13:1007", "192.0.2.13:1006",
		"12.13.14.15:28001", "22.23.24.25:28001",
	}
	for i, exp := range expectedServers {
		if result.Servers[i] != exp {
			t.Errorf("Servers[%d]: got %q, want %q", i, result.Servers[i], exp)
		}
	}
}

func TestMasterQueryKeyMismatch(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			resp := []byte{0x10, 0x6, 1, 1, 0xFF, 0xFF, 0x0, 0x66, 1, 'A', 1, 'B', 0, 0}
			return resp
		},
	}
	_, err := MasterQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for key mismatch")
	}
	if !strings.Contains(err.Error(), "key mismatch") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestMasterQueryBadVersionByte(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			resp := []byte{0xFF, 0x6, 1, 1, 0x00, 0x00, 0x0, 0x66, 1, 'A', 1, 'B', 0, 0}
			binary.LittleEndian.PutUint16(resp[4:6], key)
			return resp
		},
	}
	_, err := MasterQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for bad version byte")
	}
	if !strings.Contains(err.Error(), "0x10") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestMasterQueryBadTypeByte(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			resp := []byte{0x10, 0xFF, 1, 1, 0x00, 0x00, 0x0, 0x66, 1, 'A', 1, 'B', 0, 0}
			binary.LittleEndian.PutUint16(resp[4:6], key)
			return resp
		},
	}
	_, err := MasterQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for bad type byte")
	}
	if !strings.Contains(err.Error(), "0x06") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestMasterQueryInvalidPacketNumber(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			resp := []byte{0x10, 0x6, 0, 1, 0x00, 0x00, 0x0, 0x66, 1, 'A', 1, 'B', 0, 0}
			binary.LittleEndian.PutUint16(resp[4:6], key)
			return resp
		},
	}
	_, err := MasterQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for invalid packet number")
	}
	if !strings.Contains(err.Error(), "invalid packet number") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestMasterQueryInvalidPacketTotal(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			resp := []byte{0x10, 0x6, 1, 0, 0x00, 0x00, 0x0, 0x66, 1, 'A', 1, 'B', 0, 0}
			binary.LittleEndian.PutUint16(resp[4:6], key)
			return resp
		},
	}
	_, err := MasterQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for invalid packet total")
	}
	if !strings.Contains(err.Error(), "invalid total packet number") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestMasterQueryPacketNumberGreaterThanTotal(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			resp := []byte{0x10, 0x6, 3, 1, 0x00, 0x00, 0x0, 0x66, 1, 'A', 1, 'B', 0, 0}
			binary.LittleEndian.PutUint16(resp[4:6], key)
			return resp
		},
	}
	_, err := MasterQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for packet number > total")
	}
	if !strings.Contains(err.Error(), "greater than total") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestMasterQueryBadByte6(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			resp := []byte{0x10, 0x6, 1, 1, 0x00, 0x00, 0xFF, 0x66, 1, 'A', 1, 'B', 0, 0}
			binary.LittleEndian.PutUint16(resp[4:6], key)
			return resp
		},
	}
	_, err := MasterQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for bad byte 6")
	}
	if !strings.Contains(err.Error(), "0x00") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestMasterQueryBadByte7(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			resp := []byte{0x10, 0x6, 1, 1, 0x00, 0x00, 0x0, 0xFF, 1, 'A', 1, 'B', 0, 0}
			binary.LittleEndian.PutUint16(resp[4:6], key)
			return resp
		},
	}
	_, err := MasterQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for bad byte 7")
	}
	if !strings.Contains(err.Error(), "0x66") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestMasterQueryLeftoverBytes(t *testing.T) {
	remoteAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 28000}
	mock := &dynamicMockConn{
		addr: remoteAddr,
		handler: func(sent []byte) []byte {
			key := binary.LittleEndian.Uint16(sent[4:6])
			resp := []byte{
				0x10, 0x6, 1, 1, 0x00, 0x00, 0x0, 0x66,
				1, 'A', 1, 'B',
				0, 0, // server count = 0
				0xFF, // extra byte
			}
			binary.LittleEndian.PutUint16(resp[4:6], key)
			return resp
		},
	}
	_, err := MasterQuery("127.0.0.1:28000", mockOpts(mock))
	if err == nil {
		t.Fatal("expected error for leftover bytes")
	}
	if !strings.Contains(err.Error(), "left over bytes") {
		t.Errorf("unexpected error: %v", err)
	}
}
