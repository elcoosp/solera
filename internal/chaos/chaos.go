// Package chaos implements kill -9 and slow-disk chaos testing for the Solera
// storage engine. It verifies that after a simulated crash (new mover over the
// same segment log) and under slow/delayed I/O, no read ever returns corrupt
// data: either the correct bytes or an error.
package chaos

import (
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/elcoosp/solera/internal/device"
	"github.com/elcoosp/solera/internal/mover"
	"github.com/elcoosp/solera/internal/pool"
	"github.com/elcoosp/solera/internal/segment"
)

// ChaosDevice wraps a Device with fault injection for chaos testing: random
// delays (slow disk) and random read/write failures.
//
//nolint:revive // name intentionally stutters with package name for clarity
type ChaosDevice struct {
	device.Device
	mu     sync.Mutex
	rng    *rand.Rand
	delayW time.Duration // max write delay
	delayR time.Duration // max read delay
	failW  float64       // write failure probability [0,1]
	failR  float64       // read failure probability [0,1]
}

// WriteAt writes to the underlying device with optional random delay and
// failure injection.
func (d *ChaosDevice) WriteAt(b []byte, off int64) (int, error) {
	var delay time.Duration
	d.mu.Lock()
	if d.delayW > 0 {
		delay = time.Duration(d.rng.Float64() * float64(d.delayW))
	}
	if d.rng.Float64() < d.failW {
		d.mu.Unlock()
		return 0, fmt.Errorf("injected write failure: %w", device.ErrIO)
	}
	dev := d.Device
	d.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	n, err := dev.WriteAt(b, off)
	if err != nil {
		return n, fmt.Errorf("solera: chaos write at %d: %w", off, err)
	}
	return n, nil
}

// ReadAt reads from the underlying device with optional random delay and
// failure injection.
func (d *ChaosDevice) ReadAt(b []byte, off int64) (int, error) {
	var delay time.Duration
	d.mu.Lock()
	if d.delayR > 0 {
		delay = time.Duration(d.rng.Float64() * float64(d.delayR))
	}
	if d.rng.Float64() < d.failR {
		d.mu.Unlock()
		return 0, fmt.Errorf("injected read failure: %w", device.ErrIO)
	}
	dev := d.Device
	d.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	n, err := dev.ReadAt(b, off)
	if err != nil {
		return n, fmt.Errorf("solera: chaos read at %d: %w", off, err)
	}
	return n, nil
}

// SetDelay sets the maximum read/write delay for slow-disk chaos.
func (d *ChaosDevice) SetDelay(w, r time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.delayW = w
	d.delayR = r
}

// SetFail sets the read/write failure probabilities.
func (d *ChaosDevice) SetFail(w, r float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failW = w
	d.failR = r
}

// Runner executes chaos iterations against a mover backed by a ChaosDevice.
type Runner struct {
	cdev      *ChaosDevice
	memDev    *device.MemDevice
	blockSize uint32
	numBlocks int
	seed      uint64
}

// NewRunner creates a chaos runner with a 16 MiB segment device.
func NewRunner(blockSize uint32, numBlocks int, seed uint64) *Runner {
	memDev := device.NewMemDevice(1 << 24)
	return &Runner{
		memDev:    memDev,
		cdev:      &ChaosDevice{Device: memDev, rng: rand.New(rand.NewPCG(seed, 1))},
		blockSize: blockSize,
		numBlocks: numBlocks,
		seed:      seed,
	}
}

// newMover opens a fresh segment over the same underlying device and returns a
// new mover. This simulates a kill -9 restart: the segment log (NVMe tier)
// persists across restarts via the MemDevice high-water mark, while the mover's
// in-memory state is lost.
func (r *Runner) newMover() *mover.Mover {
	seg, err := segment.Open(r.cdev, 1<<24)
	if err != nil {
		panic(err)
	}
	p := pool.New(r.blockSize, r.numBlocks, 4)
	return mover.New(p, seg)
}

// SetSlowDisk enables slow-disk chaos with the given max read/write delays.
func (r *Runner) SetSlowDisk(w, readDelay time.Duration) {
	r.cdev.SetDelay(w, readDelay)
}

// SetFailures sets read/write failure probabilities.
func (r *Runner) SetFailures(w, readFail float64) {
	r.cdev.SetFail(w, readFail)
}

// Model tracks expected key -> data for verification.
type Model struct {
	mu   sync.Mutex
	data map[[32]byte][]byte
	live [][32]byte
}

// NewModel creates a new expected-value model for chaos verification.
func NewModel() *Model {
	return &Model{data: make(map[[32]byte][]byte)}
}

// Put records a key->data mapping in the model.
func (m *Model) Put(key [32]byte, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = append([]byte(nil), data...)
	m.live = append(m.live, key)
}

// Delete removes a key from the model.
func (m *Model) Delete(key [32]byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	for i, k := range m.live {
		if k == key {
			m.live = append(m.live[:i], m.live[i+1:]...)
			break
		}
	}
}

// Get returns the data for a key from the model, if present.
func (m *Model) Get(key [32]byte) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.data[key]
	if !ok {
		return nil, false
	}
	out := append([]byte(nil), d...)
	return out, true
}

// Snapshot returns a copy of all live keys in the model.
func (m *Model) Snapshot() [][32]byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([][32]byte, len(m.live))
	copy(out, m.live)
	return out
}

// Len returns the number of live keys in the model.
func (m *Model) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.data)
}

// randKey generates a random 32-byte key.
func randKey(rng *rand.Rand) [32]byte {
	var k [32]byte
	binaryLittleEndianUint64(k[0:8], rng.Uint64())
	binaryLittleEndianUint64(k[8:16], rng.Uint64())
	binaryLittleEndianUint64(k[16:24], rng.Uint64())
	binaryLittleEndianUint64(k[24:32], rng.Uint64())
	return k
}

func binaryLittleEndianUint64(b []byte, v uint64) {
	b[0] = byte(v)
	b[1] = byte(v >> 8)
	b[2] = byte(v >> 16)
	b[3] = byte(v >> 24)
	b[4] = byte(v >> 32)
	b[5] = byte(v >> 40)
	b[6] = byte(v >> 48)
	b[7] = byte(v >> 56)
}

// randBytes generates n random bytes.
func randBytes(rng *rand.Rand, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.Uint32N(256))
	}
	return b
}
