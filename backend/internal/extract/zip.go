package extract

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/url"
	"path"
	"strings"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// errMissing is a part the package does not hold.
var errMissing = errors.New("extract: part missing")

// ooxml is a zipped Office package read within the zip bounds: the number
// of entries, and the running total of decompressed bytes over every entry
// opened, checked against the declared size before reading and against
// what is really read.
type ooxml struct {
	files map[string]*zip.File // by lower-case name: part names are case-insensitive
	data  []byte               // the package, for entries found by name (openAt)
	lim   Limits
	used  int64
}

// cfbMagic starts an OLE compound file: a legacy Office binary, or an Office
// document protected by a password (its package is encrypted inside).
var cfbMagic = []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}

// openOOXML opens an Office package.
func openOOXML(data []byte, lim Limits) (*ooxml, error) {
	if bytes.HasPrefix(data, cfbMagic) {
		if bytes.Contains(data, utf16le("EncryptedPackage")) {
			return nil, ErrEncrypted
		}
		return nil, ErrUnsupported
	}
	data = zipEndFixed(data)
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, corrupt(err)
	}
	if len(zr.File) > lim.MaxZipEntries {
		return nil, ErrTooLarge
	}
	z := &ooxml{files: make(map[string]*zip.File, len(zr.File)), data: data, lim: lim}
	for _, f := range zr.File {
		// Some writers separate folders with backslashes (xl\workbook.xml).
		name := strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(f.Name, `\`, "/"), "/"))
		if _, dup := z.files[name]; !dup {
			z.files[name] = f
		}
	}
	return z, nil
}

// zipEndFixed repairs a package whose end record places the central
// directory after where it really is: some writers miscount it, Excel and
// Google Sheets read such files anyway, and Go's reader takes the gap for a
// negative base offset and reads every entry before the start of the
// file. The offset is set to where the directory really is (the end record
// less the directory's size, where a directory entry starts), in a copy.
// Any other package (data prepended to the archive, zip64) is left as is.
func zipEndFixed(data []byte) []byte {
	const endLen = 22
	if len(data) < endLen {
		return data
	}
	from := max(len(data)-endLen-0xFFFF, 0) // the end record, then a comment of 64 KiB at most
	i := bytes.LastIndex(data[from:], []byte("PK\x05\x06"))
	if i < 0 {
		return data
	}
	i += from
	if i+endLen > len(data) {
		return data
	}
	size := int64(binary.LittleEndian.Uint32(data[i+12:]))
	off := int64(binary.LittleEndian.Uint32(data[i+16:]))
	real := int64(i) - size
	if off == 0xFFFFFFFF || real < 0 || off <= real || !bytes.HasPrefix(data[real:], []byte("PK\x01\x02")) {
		return data
	}
	fixed := bytes.Clone(data)
	binary.LittleEndian.PutUint32(fixed[i+16:], uint32(real))
	return fixed
}

func utf16le(s string) []byte {
	b := make([]byte, 0, 2*len(s))
	for i := 0; i < len(s); i++ {
		b = append(b, s[i], 0)
	}
	return b
}

// has reports whether the package holds a part.
func (z *ooxml) has(name string) bool {
	_, ok := z.files[strings.ToLower(name)]
	return ok
}

// names lists the parts whose lower-case name has the prefix.
func (z *ooxml) names(prefix string) []string {
	var out []string
	for name := range z.files {
		if strings.HasPrefix(name, prefix) {
			out = append(out, name)
		}
	}
	return out
}

// open streams one part, counting its bytes against the budget.
func (z *ooxml) open(name string) (io.ReadCloser, error) {
	f := z.files[strings.ToLower(strings.TrimPrefix(name, "/"))]
	if f == nil {
		return nil, errMissing
	}
	if f.UncompressedSize64 > uint64(max(z.lim.MaxZipBytes-z.used, 0)) {
		return nil, ErrTooLarge
	}
	rc, err := f.Open()
	if errors.Is(err, zip.ErrFormat) {
		// No entry where the directory says: some writers miscount the
		// offsets after an entry. Excel finds the entry anyway, and so do
		// we, by its name.
		rc, err = z.openAt(f)
	}
	if err != nil {
		return nil, corrupt(fmt.Errorf("%s: %w", name, err))
	}
	return &budgetReader{rc: rc, z: z, name: name}, nil
}

// localSig starts an entry's local header.
var localSig = []byte("PK\x03\x04")

// openAt reads an entry from its local header, found by its name where the
// directory's offset is wrong. Its data should follow the header's name and
// extra field; a writer that miscounts offsets may also write an extra
// field its header does not count (36 bytes of NTFS times), so the data is
// looked for from there, a few bytes further at most (openAtMaxSkip): the
// first start whose data inflates (or is stored) to exactly the size and
// CRC the directory gives is the entry, read whole (the budget was checked
// against that size by open). Nothing else is taken for it.
func (z *ooxml) openAt(f *zip.File) (io.ReadCloser, error) {
	name := []byte(f.Name)
	for from := 0; from < len(z.data); {
		i := bytes.Index(z.data[from:], localSig)
		if i < 0 {
			break
		}
		pos := from + i
		from = pos + len(localSig)
		if pos+30 > len(z.data) {
			break
		}
		h := z.data[pos : pos+30]
		nlen, elen := int(binary.LittleEndian.Uint16(h[26:])), int(binary.LittleEndian.Uint16(h[28:]))
		if pos+30+nlen > len(z.data) || !bytes.Equal(z.data[pos+30:pos+30+nlen], name) {
			continue
		}
		method := binary.LittleEndian.Uint16(h[8:])
		if method != zip.Store && method != zip.Deflate {
			return nil, zip.ErrAlgorithm
		}
		after := pos + 30 + nlen // where the extra field starts
		starts := []int{after + elen}
		for skip := 0; skip <= openAtMaxSkip; skip++ {
			if skip != elen {
				starts = append(starts, after+skip)
			}
		}
		for _, start := range starts {
			if b, ok := z.entryAt(start, method, f); ok {
				return io.NopCloser(bytes.NewReader(b)), nil
			}
		}
		return nil, zip.ErrChecksum
	}
	return nil, zip.ErrFormat
}

// xmlStart reports data that starts like an XML part: "<", after a UTF-8
// byte order mark, or UTF-16's.
func xmlStart(b []byte) bool {
	b = bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})
	return len(b) > 0 && (b[0] == '<' || b[0] == 0xff || b[0] == 0xfe)
}

// openAtMaxSkip is how far past the header's name openAt looks for data.
const openAtMaxSkip = 128

// entryAt is the entry's content when its data starts at start: exactly
// the directory's size, and its CRC.
func (z *ooxml) entryAt(start int, method uint16, f *zip.File) ([]byte, bool) {
	if start >= len(z.data) {
		return nil, false
	}
	raw := bytes.NewReader(z.data[start:])
	var r io.Reader = raw
	if method == zip.Store && f.UncompressedSize64 > 0 && !xmlStart(z.data[start:]) {
		return nil, false // the parts read are XML: a stored one starts like it
	}
	if method == zip.Deflate {
		fr := flate.NewReader(raw)
		defer fr.Close()
		r = fr
	}
	b, err := io.ReadAll(io.LimitReader(r, int64(f.UncompressedSize64)))
	if err != nil || uint64(len(b)) != f.UncompressedSize64 || crc32.ChecksumIEEE(b) != f.CRC32 {
		return nil, false
	}
	return b, true
}

type budgetReader struct {
	rc   io.ReadCloser
	z    *ooxml
	name string
}

func (r *budgetReader) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	r.z.used += int64(n)
	if r.z.used > r.z.lim.MaxZipBytes {
		return n, ErrTooLarge
	}
	if err != nil && err != io.EOF {
		return n, corrupt(fmt.Errorf("%s: %w", r.name, err))
	}
	return n, err
}

func (r *budgetReader) Close() error { return r.rc.Close() }

// decoder opens a part as an XML token stream. A UTF-16 part (with its BOM)
// is decoded first; a declared legacy encoding goes through CharsetReader.
func (z *ooxml) decoder(name string) (*xml.Decoder, io.Closer, error) {
	rc, err := z.open(name)
	if err != nil {
		return nil, nil, err
	}
	br := bufio.NewReaderSize(rc, 64<<10)
	var r io.Reader = br
	if head, _ := br.Peek(3); len(head) >= 2 {
		switch {
		case head[0] == 0xff && head[1] == 0xfe:
			r = unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder().Reader(br)
		case head[0] == 0xfe && head[1] == 0xff:
			r = unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder().Reader(br)
		case len(head) == 3 && head[0] == 0xef && head[1] == 0xbb && head[2] == 0xbf:
			_, _ = br.Discard(3)
		}
	}
	d := xml.NewDecoder(r)
	d.CharsetReader = charsetReader
	return d, rc, nil
}

// charsetReader accepts the encodings an Office part may declare: UTF-16
// (already decoded from its BOM), Latin-1 and Windows-1252.
func charsetReader(label string, in io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "utf-8", "utf8", "utf-16", "utf16", "utf-16le", "utf-16be", "unicode":
		return in, nil
	case "iso-8859-1", "latin1", "latin-1", "iso8859-1":
		return charmap.ISO8859_1.NewDecoder().Reader(in), nil
	case "windows-1252", "cp1252":
		return charmap.Windows1252.NewDecoder().Reader(in), nil
	}
	return nil, ErrUnsupported
}

// rel is one relationship of a part.
type rel struct {
	typ, target string
	external    bool
}

// rels reads a relationships part (missing: none). Targets are resolved
// against dir, the folder of the source part.
func (z *ooxml) rels(name, dir string) map[string]rel {
	out := map[string]rel{}
	d, c, err := z.decoder(name)
	if err != nil {
		return out
	}
	defer c.Close()
	for {
		tok, err := d.Token()
		if err != nil {
			return out
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "Relationship" {
			continue
		}
		id := attr(se, "Id")
		r := rel{typ: attr(se, "Type"), external: strings.EqualFold(attr(se, "TargetMode"), "External")}
		if !r.external {
			r.target = resolvePart(dir, attr(se, "Target"))
		}
		if id != "" {
			out[id] = r
		}
	}
}

// resolvePart turns a relationship target into a part name.
func resolvePart(dir, target string) string {
	if t, err := url.PathUnescape(target); err == nil {
		target = t
	}
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(path.Clean(target), "/")
	}
	return strings.TrimPrefix(path.Clean(path.Join(dir, target)), "/")
}

// mainPart is the package's main part as its root relationships name it
// (_rels/.rels, type officeDocument), else def: most writers use the
// conventional name, some another (word/document2.xml).
func (z *ooxml) mainPart(def string) string {
	for _, r := range z.rels("_rels/.rels", "") {
		if strings.HasSuffix(r.typ, "/officeDocument") && !r.external && z.has(r.target) {
			return strings.ToLower(r.target)
		}
	}
	return def
}

// related is the part a part's relationships name with this type suffix
// ("/styles"), else def.
func (z *ooxml) related(part, typ, def string) string {
	for _, r := range z.rels(relsOf(part), path.Dir(part)) {
		if strings.HasSuffix(r.typ, typ) && !r.external && z.has(r.target) {
			return strings.ToLower(r.target)
		}
	}
	return def
}

// relsOf is the relationships part of a part: word/document.xml →
// word/_rels/document.xml.rels.
func relsOf(part string) string {
	return path.Join(path.Dir(part), "_rels", path.Base(part)+".rels")
}

// attr is the value of the attribute with this local name, whatever its
// namespace.
func attr(se xml.StartElement, local string) string {
	for _, a := range se.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// nsAttr is the value of a namespaced attribute (r:id), as opposed to an
// unqualified one with the same local name.
func nsAttr(se xml.StartElement, local string) string {
	for _, a := range se.Attr {
		if a.Name.Local == local && a.Name.Space != "" {
			return a.Value
		}
	}
	return ""
}
