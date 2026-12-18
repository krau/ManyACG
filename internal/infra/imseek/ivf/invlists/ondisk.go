package invlists

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// On-disk format for invlists.bin (all integers little-endian):
//
//	Header:
//	  nlist       u64
//	  codeSize    u64
//	  listLen     [nlist]u64   number of entries per list
//	  listOffset  [nlist]u64   absolute file offset of each list's payload
//	  listSize    [nlist]u64   total compressed bytes (ids blob + codes blob)
//	  listSplit   [nlist]u64   byte length of the compressed ids blob
//
//	Per-list payload at listOffset[i], length listSize[i]:
//	  [0 .. split)      zstd-compressed ids   (listLen[i]*8 raw bytes, u64 LE)
//	  [split .. size)   zstd-compressed codes (listLen[i]*codeSize raw bytes)
//
// Empty lists are skipped; their header entries remain zero.
const (
	headerFixed = 16 // nlist u64 + codeSize u64
	maxNList    = 1 << 24
	maxCodeSize = 1 << 16
)

func Save(il InvertedLists, path string, codeSize, level int) error {
	nlist := il.NList()
	if nlist <= 0 || nlist > maxNList {
		return fmt.Errorf("invlists save: invalid nlist %d", nlist)
	}
	if codeSize <= 0 || codeSize > maxCodeSize {
		return fmt.Errorf("invlists save: invalid codeSize %d", codeSize)
	}

	f, err := os.CreateTemp(filepath.Dir(path), ".invlists-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func(e error) error {
		f.Close()
		os.Remove(tmp)
		return e
	}

	listLen := make([]uint64, nlist)
	listOffset := make([]uint64, nlist)
	listSize := make([]uint64, nlist)
	listSplit := make([]uint64, nlist)

	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(level)))
	if err != nil {
		return cleanup(err)
	}
	defer enc.Close()

	w := bufio.NewWriter(f)

	headerSize := headerFixed + 4*8*nlist
	if _, err := f.Seek(int64(headerSize), io.SeekStart); err != nil {
		return cleanup(err)
	}

	offset := uint64(headerSize)
	idBuf := make([]byte, 0)
	for i := range nlist {
		ids, codes, err := il.GetList(i)
		if err != nil {
			return cleanup(err)
		}
		if len(ids) == 0 {
			continue
		}
		if len(ids) != len(codes) {
			return cleanup(fmt.Errorf("invlists save: list %d ids/codes length mismatch (%d vs %d)", i, len(ids), len(codes)))
		}
		if cap(idBuf) < len(ids)*8 {
			idBuf = make([]byte, len(ids)*8)
		}
		idBuf = idBuf[:len(ids)*8]
		for j, id := range ids {
			binary.LittleEndian.PutUint64(idBuf[j*8:], id)
		}
		flat := make([]byte, 0, len(codes)*codeSize)
		for _, c := range codes {
			flat = append(flat, c...)
		}

		compIDs := enc.EncodeAll(idBuf, nil)
		compCodes := enc.EncodeAll(flat, nil)

		if _, err := w.Write(compIDs); err != nil {
			return cleanup(err)
		}
		if _, err := w.Write(compCodes); err != nil {
			return cleanup(err)
		}

		listLen[i] = uint64(len(ids))
		listOffset[i] = offset
		listSize[i] = uint64(len(compIDs) + len(compCodes))
		listSplit[i] = uint64(len(compIDs))
		offset += listSize[i]
	}
	if err := w.Flush(); err != nil {
		return cleanup(err)
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return cleanup(err)
	}
	hw := bufio.NewWriter(f)
	if err := binary.Write(hw, binary.LittleEndian, uint64(nlist)); err != nil {
		return cleanup(err)
	}
	if err := binary.Write(hw, binary.LittleEndian, uint64(codeSize)); err != nil {
		return cleanup(err)
	}
	for _, arr := range [][]uint64{listLen, listOffset, listSize, listSplit} {
		if err := binary.Write(hw, binary.LittleEndian, arr); err != nil {
			return cleanup(err)
		}
	}
	if err := hw.Flush(); err != nil {
		return cleanup(err)
	}
	if err := f.Sync(); err != nil {
		return cleanup(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

type OnDisk struct {
	nlist      int
	codeSize   int
	listLen    []uint64
	listOffset []uint64
	listSize   []uint64
	listSplit  []uint64

	mu     sync.RWMutex
	closed bool
	file   *os.File
	dec    *zstd.Decoder
}

func LoadOnDisk(path string) (*OnDisk, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	r := bufio.NewReader(f)
	var nlist, codeSize uint64
	if err := binary.Read(r, binary.LittleEndian, &nlist); err != nil {
		f.Close()
		return nil, err
	}
	if err := binary.Read(r, binary.LittleEndian, &codeSize); err != nil {
		f.Close()
		return nil, err
	}
	if nlist == 0 || nlist > maxNList {
		f.Close()
		return nil, fmt.Errorf("invlists load %s: invalid nlist %d", path, nlist)
	}
	if codeSize == 0 || codeSize > maxCodeSize {
		f.Close()
		return nil, fmt.Errorf("invlists load %s: invalid codeSize %d", path, codeSize)
	}
	dec, err := zstd.NewReader(nil)
	if err != nil {
		f.Close()
		return nil, err
	}
	od := &OnDisk{
		nlist:      int(nlist),
		codeSize:   int(codeSize),
		listLen:    make([]uint64, nlist),
		listOffset: make([]uint64, nlist),
		listSize:   make([]uint64, nlist),
		listSplit:  make([]uint64, nlist),
		file:       f,
		dec:        dec,
	}
	for _, arr := range [][]uint64{od.listLen, od.listOffset, od.listSize, od.listSplit} {
		if err := binary.Read(r, binary.LittleEndian, arr); err != nil {
			dec.Close()
			f.Close()
			return nil, err
		}
	}
	return od, nil
}

func (o *OnDisk) CodeSize() int { return o.codeSize }

func (o *OnDisk) NList() int { return o.nlist }

func (o *OnDisk) ListLen(listNo int) int {
	if listNo < 0 || listNo >= o.nlist {
		return 0
	}
	return int(o.listLen[listNo])
}

func (o *OnDisk) GetList(listNo int) ([]uint64, [][]byte, error) {
	if listNo < 0 || listNo >= o.nlist {
		return nil, nil, fmt.Errorf("list %d out of range [0,%d)", listNo, o.nlist)
	}
	n := int(o.listLen[listNo])
	if n == 0 {
		return nil, nil, nil
	}
	size := int(o.listSize[listNo])
	offset := int64(o.listOffset[listNo])
	split := int(o.listSplit[listNo])
	if size < 0 || split < 0 || split > size {
		return nil, nil, fmt.Errorf("corrupt list %d header: size=%d split=%d", listNo, size, split)
	}

	o.mu.RLock()
	defer o.mu.RUnlock()
	if o.closed || o.file == nil || o.dec == nil {
		return nil, nil, errors.New("invlists: closed")
	}

	buf := make([]byte, size)
	if _, err := o.file.ReadAt(buf, offset); err != nil {
		return nil, nil, fmt.Errorf("read list %d: %w", listNo, err)
	}

	idBytes, err := o.dec.DecodeAll(buf[:split], make([]byte, 0, n*8))
	if err != nil {
		return nil, nil, fmt.Errorf("decompress ids list %d: %w", listNo, err)
	}
	if len(idBytes) < n*8 {
		return nil, nil, fmt.Errorf("corrupt ids list %d: got %d bytes, need %d", listNo, len(idBytes), n*8)
	}
	codeBytes, err := o.dec.DecodeAll(buf[split:], make([]byte, 0, n*o.codeSize))
	if err != nil {
		return nil, nil, fmt.Errorf("decompress codes list %d: %w", listNo, err)
	}
	if len(codeBytes) < n*o.codeSize {
		return nil, nil, fmt.Errorf("corrupt codes list %d: got %d bytes, need %d", listNo, len(codeBytes), n*o.codeSize)
	}

	ids := make([]uint64, n)
	for i := range n {
		ids[i] = binary.LittleEndian.Uint64(idBytes[i*8:])
	}
	codes := make([][]byte, n)
	for i := range n {
		codes[i] = codeBytes[i*o.codeSize : (i+1)*o.codeSize]
	}
	return ids, codes, nil
}

func (o *OnDisk) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil
	}
	o.closed = true
	if o.dec != nil {
		o.dec.Close()
		o.dec = nil
	}
	if o.file != nil {
		err := o.file.Close()
		o.file = nil
		return err
	}
	return nil
}
