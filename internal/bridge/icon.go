package bridge

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"sort"
)

// All resource offsets are relative to the resource directory, except for
// the RVA in an IMAGE_RESOURCE_DATA_ENTRY. Stay inside the validated range.
type peResources struct{ offset, rva, size int64 }

const directoryBit = 1 << 31

type resourceTree []byte

func (b resourceTree) part(off, size int64) []byte {
	if off < 0 || size < 0 || off+size > int64(len(b)) {
		return nil
	}
	return b[off : off+size]
}

// id == -1 selects the first entry (group or language). Follow only the
// three expected levels, never recursively walk an arbitrary resource tree.
func (b resourceTree) lookup(dir, id int64) int64 {
	if dir&directoryBit == 0 {
		return -1
	}
	pos := dir &^ directoryBit
	header := b.part(pos, 16)
	if header == nil {
		return -1
	}
	count := u16(header[12:]) + u16(header[14:])
	if count > 4096 {
		return -1
	}
	for i := int64(0); i < count; i++ {
		e := b.part(pos+16+8*i, 8)
		if e == nil {
			break
		}
		if id == -1 || u32(e) == id {
			return u32(e[4:])
		}
	}
	return -1
}

func (b resourceTree) payload(rva, kind, id int64) []byte {
	family := b.lookup(directoryBit, kind)
	lang := b.lookup(family, id)
	leaf := b.lookup(lang, -1)
	if leaf < 0 || leaf&directoryBit != 0 {
		return nil
	}
	entry := b.part(leaf, 16)
	if entry == nil || u32(entry[4:]) > 1<<20 {
		return nil
	}
	return b.part(u32(entry)-rva, u32(entry[4:]))
}

func (r peResources) icon(f io.ReaderAt) []byte {
	if r.size < 16 || r.size > 16<<20 {
		return nil
	}
	tree := make(resourceTree, r.size)
	if _, err := f.ReadAt(tree, r.offset); err != nil {
		return nil
	}
	group := tree.payload(r.rva, 14, -1) // RT_GROUP_ICON
	if len(group) < 6 || u16(group) != 0 || u16(group[2:]) != 1 {
		return nil
	}
	n := int(u16(group[4:]))
	if n > 64 || len(group) < 6+14*n {
		return nil
	}
	type candidate struct {
		size      int
		depth, id int64
	}
	var icons []candidate
	for i := 0; i < n; i++ {
		e := group[6+14*i:]
		if e[0] != e[1] {
			continue
		}
		size := int(e[0])
		if size == 0 {
			size = 256
		}
		icons = append(icons, candidate{size, u16(e[6:]), u16(e[12:])})
	}
	sort.SliceStable(icons, func(i, j int) bool {
		if icons[i].size == icons[j].size {
			return icons[i].depth > icons[j].depth
		}
		return icons[i].size > icons[j].size
	})
	for _, c := range icons {
		data := tree.payload(r.rva, 3, c.id) // RT_ICON
		img := decodeIcon(data, c.size)
		if img == nil {
			continue
		}
		var out bytes.Buffer
		if png.Encode(&out, img) == nil {
			return out.Bytes()
		}
	}
	return nil
}

// Re-encode untrusted pixels instead of delivering the raw resource to
// desktop image decoders. Icon DIBs store the XOR image and AND mask together.
func decodeIcon(data []byte, size int) image.Image {
	if size < 1 || size > 256 {
		return nil
	}
	if config, err := png.DecodeConfig(bytes.NewReader(data)); err == nil {
		if config.Width != size || config.Height != size {
			return nil
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return nil
		}
		return img
	}
	if len(data) < 40 || u32(data) != 40 || u32(data[4:]) != int64(size) || u32(data[8:]) != int64(2*size) || u16(data[12:]) != 1 || u32(data[16:]) != 0 {
		return nil
	}
	bits := int(u16(data[14:]))
	// Many Win32 applications (including 7-Zip) use indexed DIBs.
	colors := int(u32(data[32:]))
	switch bits {
	case 1, 4, 8:
		if colors == 0 {
			colors = 1 << bits
		}
		if colors > 1<<bits {
			return nil
		}
	case 24, 32:
		if colors != 0 {
			return nil
		}
	default:
		return nil
	}
	pixels := 40 + 4*colors
	stride := ((size*bits + 31) / 32) * 4
	maskStride := ((size + 31) / 32) * 4
	end := pixels + stride*size
	if len(data) < end {
		return nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	hasAlpha := false
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			src := pixels + (size-1-y)*stride + x*bits/8
			if colors > 0 {
				index := int(data[src]>>(8-bits-x*bits%8)) & ((1 << bits) - 1)
				if index >= colors {
					return nil
				}
				src = 40 + 4*index
			}
			dst := img.PixOffset(x, y)
			img.Pix[dst], img.Pix[dst+1], img.Pix[dst+2] = data[src+2], data[src+1], data[src]
			if bits == 32 {
				img.Pix[dst+3] = data[src+3]
				hasAlpha = hasAlpha || data[src+3] != 0
			}
		}
	}
	if !hasAlpha {
		if len(data) < end+maskStride*size {
			return nil
		}
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				if data[end+(size-1-y)*maskStride+x/8]&(0x80>>(x%8)) == 0 {
					img.Pix[img.PixOffset(x, y)+3] = 255
				}
			}
		}
	}
	return img
}
