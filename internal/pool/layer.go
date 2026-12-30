package pool

import (
	"hash/crc32"
	"sort"
)

// extent is a run of addresses a layer wrote, and where its bytes are in the layer's data.
type extent struct {
	at, size uint64
	place    uint64 // noPlace for zeros
}

// layer is one frozen layer of a disk or of a memory region.
type layer interface {
	index() []extent
	// piece names the block of data a place falls in, the unit load works in.
	piece(place uint64) (number uint64, within int)
	// load reads bytes [from, to) of a piece, or more, and says where what it read begins.
	load(number uint64, from, to int) (base int, data []byte, err error)
	// physical orders pieces by their place in the pool file.
	physical(number uint64) int64
}

type extents []extent

func (e extents) index() []extent { return e }

// check refuses runs that overlap or are out of order, and runs whose end is past the largest number there is: what
// reads them adds the two without a second look.
func (e extents) check() error {
	var end uint64
	for _, x := range e {
		if x.at < end {
			return corrupt("a layer's index is out of order")
		}
		if x.size > noPlace-x.at || (x.place != noPlace && x.size > noPlace-x.place) {
			return corrupt("a layer's index has a run without an end")
		}
		end = x.at + x.size
	}
	return nil
}

// within calls do for each part of [from, to) the extents cover.
func within(e []extent, from, to uint64, do func(from, to, place uint64)) {
	i := sort.Search(len(e), func(i int) bool { return e[i].at+e[i].size > from })
	for ; i < len(e) && e[i].at < to; i++ {
		x, y := max(from, e[i].at), min(to, e[i].at+e[i].size)
		place := e[i].place
		if place != noPlace {
			place += x - e[i].at
		}
		do(x, y, place)
	}
}

// memoryLayer is the pages one capture saved. Every 1 MiB of its data has a crc32c.
type memoryLayer struct {
	extents
	pool   *Pool
	places []int64
	data   uint64 // where the data starts in the stream
	size   uint64
	crcs   []uint32
}

func (p *Pool) memoryLayer(name string) (*memoryLayer, error) {
	places, err := p.places(kindMemory, name)
	if err != nil {
		return nil, err
	}
	if len(places) == 0 {
		return nil, corrupt("memory layer %s is not in the pool", name)
	}
	header, err := p.stream(places, 0, PageSize)
	if err != nil {
		return nil, err
	}
	runs, size, piece, data := le.Uint64(header[16:]), le.Uint64(header[24:]), le.Uint64(header[32:]), le.Uint64(header[40:])
	if !sealed(header, "VXMM") || piece != pieceSize || runs > size/PageSize {
		return nil, corrupt("memory layer %s has an index of another kind", name)
	}
	if all := uint64(len(places)) * room; size > all || data > all-size {
		return nil, corrupt("memory layer %s has more data than segments", name)
	}
	pieces := (size + pieceSize - 1) / pieceSize
	body, err := p.stream(places, PageSize, int(runs*16+pieces*4))
	if err != nil {
		return nil, err
	}
	if crc32.Checksum(body, castagnoli) != le.Uint32(header[48:]) {
		return nil, corrupt("memory layer %s fails its index checksum", name)
	}
	l := &memoryLayer{pool: p, places: places, data: data, size: size, extents: make(extents, runs), crcs: make([]uint32, pieces)}
	var place uint64
	for i := range l.extents {
		at, n := le.Uint64(body[i*16:]), le.Uint64(body[i*16+8:])
		if at%PageSize != 0 || n%PageSize != 0 {
			return nil, corrupt("memory layer %s holds part of a page", name)
		}
		if n > size-place {
			return nil, corrupt("memory layer %s holds more or less than its index says", name)
		}
		l.extents[i] = extent{at, n, place}
		place += n
	}
	if place != size {
		return nil, corrupt("memory layer %s holds more or less than its index says", name)
	}
	for i := range l.crcs {
		l.crcs[i] = le.Uint32(body[runs*16+uint64(i)*4:])
	}
	return l, l.check()
}

func (l *memoryLayer) piece(place uint64) (uint64, int) {
	return place / pieceSize, int(place % pieceSize)
}

func (l *memoryLayer) physical(number uint64) int64 {
	at := l.data + number*pieceSize
	return l.places[at/room] + PageSize + int64(at%room)
}

func (l *memoryLayer) load(number uint64, _, _ int) (int, []byte, error) {
	from := number * pieceSize
	data, err := l.pool.stream(l.places, l.data+from, int(min(pieceSize, l.size-from)))
	if err != nil {
		return 0, nil, err
	}
	if crc32.Checksum(data, castagnoli) != l.crcs[number] {
		return 0, nil, corrupt("a piece of a memory layer fails its checksum")
	}
	return 0, data, nil
}

// diskLayer is the sectors written to a disk between two captures. The pool keeps no checksum of its data, only of
// its map.
type diskLayer struct {
	extents
	pool *Pool
	log  []int64
}

func (p *Pool) diskLayer(name string) (*diskLayer, error) {
	log, err := p.places(kindLog, name)
	if err != nil {
		return nil, err
	}
	places, err := p.places(kindMap, name)
	if err != nil {
		return nil, err
	}
	l := &diskLayer{pool: p, log: log}
	if len(places) == 0 {
		if len(log) != 0 {
			return nil, corrupt("disk layer %s has data and no map", name)
		}
		return l, nil // a layer nothing was written to leaves nothing in the pool
	}
	header, err := p.stream(places, 0, PageSize)
	if err != nil {
		return nil, err
	}
	const entry, sector = 24, 512
	count := le.Uint64(header[32:])
	if !sealed(header, "VXMP") || count > uint64(len(places))*room/entry {
		return nil, corrupt("disk layer %s has a map of another kind", name)
	}
	body, err := p.stream(places, PageSize, int(count*entry))
	if err != nil {
		return nil, err
	}
	if crc32.Checksum(body, castagnoli) != le.Uint32(header[40:]) {
		return nil, corrupt("disk layer %s fails its map checksum", name)
	}
	for i := uint64(0); i < count; i++ {
		e := body[i*entry:]
		first, sectors := le.Uint64(e), le.Uint64(e[8:])
		if first > noPlace/sector || sectors > noPlace/sector {
			return nil, corrupt("disk layer %s has a run past the end of any disk", name)
		}
		l.extents = append(l.extents, extent{first * sector, sectors * sector, le.Uint64(e[16:])})
	}
	return l, l.check()
}

func (l *diskLayer) piece(place uint64) (uint64, int) {
	return place / pieceSize, int(place % pieceSize)
}

func (l *diskLayer) physical(number uint64) int64 {
	at := number * pieceSize
	if at/segmentSize >= uint64(len(l.log)) || l.log[at/segmentSize] == gone {
		return gone
	}
	return l.log[at/segmentSize] + int64(at%segmentSize)
}

func (l *diskLayer) load(number uint64, from, to int) (int, []byte, error) {
	at := l.physical(number)
	if at == gone {
		return 0, nil, corrupt("a disk layer's map points at a segment that is not in the pool")
	}
	data := make([]byte, to-from)
	_, err := l.pool.file.ReadAt(data, at+int64(from))
	return from, data, err
}
