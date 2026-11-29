package procmacro

import (
	"encoding/json"
	"fmt"
	"sort"

	"cmd/compile/internal/rust/base"
)

// Protocol-level messages shared by both wire formats. Field meanings follow
// proc_macro_api::{bidirectional_protocol,legacy_protocol}::msg.

// Protocol selects the wire format spoken with the server.
type Protocol uint8

const (
	// ProtocolAuto uses the bidirectional postcard format when the server
	// accepts it and falls back to legacy JSON otherwise.
	ProtocolAuto Protocol = iota
	// ProtocolPostcard is `--format bidirectional-postcard-prototype`:
	// COBS-framed postcard messages with server-to-client sub-requests
	// (Span::file, line/column, source_text, parent/source, join).
	ProtocolPostcard
	// ProtocolJSON is `--format json-legacy`: newline-delimited JSON
	// without sub-requests; span queries return the server's defaults.
	ProtocolJSON
)

func (p Protocol) String() string {
	switch p {
	case ProtocolAuto:
		return "auto"
	case ProtocolPostcard:
		return "bidirectional-postcard-prototype"
	case ProtocolJSON:
		return "json-legacy"
	}
	return fmt.Sprintf("Protocol(%d)", uint8(p))
}

// API versions (proc_macro_api::version).
const (
	apiExtendedLeafData = 5 // literal kinds/suffixes and ident rawness in the flat tree
	apiHashedAstID      = 6 // current; fixup marker is ast id 0
)

// spanModeRustAnalyzer is SpanMode::RustAnalyzer (spans sent as a table of
// anchor/range/context instead of opaque ids).
const spanModeRustAnalyzer = 1

type expandMsg struct {
	lib        string
	env        []EnvVar
	cwd        string
	body       flatTree
	name       string
	attrs      *flatTree
	def        uint32
	call       uint32
	mixed      uint32
	spanTable  []uint32
	hasCurrent bool
}

type expandResp struct {
	tree         flatTree
	spanTable    []uint32
	trackedEnv   []TrackedEnvVar
	trackedPaths []string
}

// Sub-request kinds (SubRequest variant indices).
const (
	subFilePath = iota
	subSourceText
	subLocalFilePath
	subLineColumn
	subByteRange
	subSpanSource
	subSpanParent
	subSpanJoin
)

// Sub-response kinds (SubResponse variant indices).
const (
	subrFilePath = iota
	subrSourceText
	subrLocalFilePath
	subrLineColumn
	subrByteRange
	subrSpanSource
	subrSpanParent
	subrSpanJoin
	subrCancel
)

type subRequest struct {
	kind   int
	fileID uint32
	offset uint32 // LineColumn
	s1, s2 rawSpan
}

type subResponse struct {
	kind       int
	str        string
	some       bool
	line, col  uint32
	start, end uint64
	span       rawSpan
}

func cancelResponse(reason string) subResponse {
	return subResponse{kind: subrCancel, str: reason}
}

// ---- postcard encodings (bidirectional protocol) ----

// BidirectionalMessage / Request variant indices.
const (
	bmRequest = iota
	bmResponse
	bmSubRequest
	bmSubResponse
)

const (
	reqListMacros = iota
	reqExpandMacro
	reqAPIVersionCheck
	reqSetConfig
)

const (
	respListMacros = iota
	respAPIVersionCheck
	respSetConfig
	respExpandMacro
)

func (e *pcEncoder) flat(ft *flatTree) {
	e.u32s(ft.subtree)
	e.u32s(ft.literal)
	e.u32s(ft.punct)
	e.u32s(ft.ident)
	e.u32s(ft.tokenTree)
	e.strs(ft.text)
}

// flatInto decodes a flat tree, reusing the slices of dst.
func (d *pcDecoder) flatInto(dst *flatTree) {
	dst.subtree = d.u32sInto(dst.subtree)
	dst.literal = d.u32sInto(dst.literal)
	dst.punct = d.u32sInto(dst.punct)
	dst.ident = d.u32sInto(dst.ident)
	dst.tokenTree = d.u32sInto(dst.tokenTree)
	dst.text = d.strsInto(dst.text)
}

func pcVersionCheck(e *pcEncoder) {
	e.varint(bmRequest)
	e.varint(reqAPIVersionCheck)
}

func pcSetConfig(e *pcEncoder) {
	e.varint(bmRequest)
	e.varint(reqSetConfig)
	e.varint(spanModeRustAnalyzer)
}

func pcListMacros(e *pcEncoder, path string) {
	e.varint(bmRequest)
	e.varint(reqListMacros)
	e.str(path)
}

func pcSubResponse(e *pcEncoder, r *subResponse) {
	e.varint(bmSubResponse)
	e.varint(uint64(r.kind))
	switch r.kind {
	case subrFilePath, subrCancel:
		e.str(r.str)
	case subrSourceText, subrLocalFilePath:
		e.optStr(r.str, r.some)
	case subrLineColumn:
		e.u32(r.line)
		e.u32(r.col)
	case subrByteRange:
		e.varint(r.start)
		e.varint(r.end)
	case subrSpanSource:
		e.rawSpan(r.span)
	case subrSpanParent:
		if !r.some {
			e.buf = append(e.buf, 0)
			return
		}
		e.buf = append(e.buf, 1)
		e.rawSpan(r.span)
	case subrSpanJoin:
		if !r.some {
			e.buf = append(e.buf, 0)
			return
		}
		e.buf = append(e.buf, 1)
		e.u32(r.span.astID)
		e.u32(r.span.start)
		e.u32(r.span.end)
		e.u32(r.span.ctx)
	default:
		base.Bugf("unknown sub-response kind %d", r.kind)
	}
}

func (e *pcEncoder) rawSpan(s rawSpan) {
	e.u32(s.fileID)
	e.u32(s.astID)
	e.u32(s.start)
	e.u32(s.end)
	e.u32(s.ctx)
}

func (d *pcDecoder) rawSpan() rawSpan {
	return rawSpan{fileID: d.u32(), astID: d.u32(), start: d.u32(), end: d.u32(), ctx: d.u32()}
}

// pcSubRequest decodes a SubRequest payload (after the variant tags).
func pcSubRequest(d *pcDecoder) subRequest {
	r := subRequest{kind: int(d.u32())}
	switch r.kind {
	case subFilePath, subLocalFilePath:
		r.fileID = d.u32()
	case subSourceText, subByteRange:
		r.fileID = d.u32()
		r.s1 = rawSpan{fileID: r.fileID, astID: d.u32(), start: d.u32(), end: d.u32()}
	case subLineColumn:
		r.fileID = d.u32()
		r.s1 = rawSpan{fileID: r.fileID, astID: d.u32()}
		r.offset = d.u32()
		r.s1.start, r.s1.end = r.offset, r.offset
	case subSpanSource, subSpanParent:
		r.s1 = d.rawSpan()
		r.fileID = r.s1.fileID
	case subSpanJoin:
		r.fileID = d.u32()
		r.s1 = rawSpan{fileID: r.fileID, astID: d.u32(), start: d.u32(), end: d.u32(), ctx: d.u32()}
		r.s2 = rawSpan{fileID: r.fileID, astID: d.u32(), start: d.u32(), end: d.u32(), ctx: d.u32()}
	default:
		d.fail(fmt.Errorf("unknown sub-request kind %d", r.kind))
	}
	return r
}

// pcMessage is a decoded server-to-client BidirectionalMessage.
type pcMessage struct {
	kind int // bmResponse or bmSubRequest
	resp pcResponse
	sub  subRequest
}

// pcResponse is a decoded Response.
type pcResponse struct {
	kind   int
	num    uint32 // ApiVersionCheck version, SetConfig span mode
	macros []Macro
	failed bool   // ListMacros / ExpandMacro returned Err
	msg    string // the Err payload
	expand expandResp
}

// decode reads a complete message; it reports false for anything but a
// well-formed Response or SubRequest.
func (m *pcMessage) decode(d *pcDecoder) bool {
	m.kind = int(d.u32())
	switch m.kind {
	case bmResponse:
		m.resp.decode(d)
	case bmSubRequest:
		m.sub = pcSubRequest(d)
	default:
		return false
	}
	return d.err == nil
}

func (r *pcResponse) decode(d *pcDecoder) {
	r.kind = int(d.u32())
	r.failed, r.msg, r.macros = false, "", nil
	switch r.kind {
	case respAPIVersionCheck, respSetConfig:
		r.num = d.u32()
	case respListMacros:
		switch d.u32() {
		case 0:
			n := d.length(2)
			r.macros = make([]Macro, 0, n)
			for range n {
				name := d.str()
				k := d.u32()
				if k > uint32(MacroBang) {
					d.fail(fmt.Errorf("invalid ProcMacroKind %d", k))
				}
				r.macros = append(r.macros, Macro{Name: name, Kind: MacroKind(k)})
			}
		case 1:
			r.failed, r.msg = true, d.str()
		default:
			d.fail(fmt.Errorf("invalid Result tag"))
		}
	case respExpandMacro:
		switch d.u32() {
		case 0:
			e := &r.expand
			d.flatInto(&e.tree)
			e.spanTable = d.u32sInto(e.spanTable)
			e.trackedEnv, e.trackedPaths = nil, nil
			n := d.length(2)
			for range n {
				name := d.str()
				val, set := d.optStr()
				e.trackedEnv = append(e.trackedEnv, TrackedEnvVar{Name: name, Value: val, Set: set})
			}
			n = d.length(1)
			for range n {
				e.trackedPaths = append(e.trackedPaths, d.str())
			}
			sort.Slice(e.trackedEnv, func(i, j int) bool { return e.trackedEnv[i].Name < e.trackedEnv[j].Name })
			sort.Strings(e.trackedPaths)
		case 1:
			r.failed, r.msg = true, d.str()
		default:
			d.fail(fmt.Errorf("invalid Result tag"))
		}
	default:
		d.fail(fmt.Errorf("unknown response kind %d", r.kind))
	}
}

// ---- JSON encodings (legacy protocol) ----

type jsonFlat struct {
	Subtree   []uint32 `json:"subtree"`
	Literal   []uint32 `json:"literal"`
	Punct     []uint32 `json:"punct"`
	Ident     []uint32 `json:"ident"`
	TokenTree []uint32 `json:"token_tree"`
	Text      []string `json:"text"`
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func toJSONFlat(ft *flatTree) *jsonFlat {
	return &jsonFlat{nonNil(ft.subtree), nonNil(ft.literal), nonNil(ft.punct), nonNil(ft.ident), nonNil(ft.tokenTree), nonNil(ft.text)}
}

func (j *jsonFlat) flat() flatTree {
	return flatTree{j.Subtree, j.Literal, j.Punct, j.Ident, j.TokenTree, j.Text}
}

type jsonGlobals struct {
	DefSite   uint32 `json:"def_site"`
	CallSite  uint32 `json:"call_site"`
	MixedSite uint32 `json:"mixed_site"`
}

type jsonExpand struct {
	Lib            string      `json:"lib"`
	Env            [][2]string `json:"env"`
	CurrentDir     *string     `json:"current_dir"`
	MacroBody      *jsonFlat   `json:"macro_body"`
	MacroName      string      `json:"macro_name"`
	Attributes     *jsonFlat   `json:"attributes"`
	HasGlobalSpans jsonGlobals `json:"has_global_spans"`
	SpanDataTable  []uint32    `json:"span_data_table"`
}

func jsonVersionCheck() ([]byte, error) {
	return json.Marshal(map[string]struct{}{"ApiVersionCheck": {}})
}

func jsonSetConfig() ([]byte, error) {
	return json.Marshal(map[string]map[string]string{"SetConfig": {"span_mode": "RustAnalyzer"}})
}

func jsonListMacros(path string) ([]byte, error) {
	return json.Marshal(map[string]map[string]string{"ListMacros": {"dylib_path": path}})
}

func jsonExpandRequest(m *expandMsg) ([]byte, error) {
	j := jsonExpand{
		Lib:            m.lib,
		Env:            make([][2]string, len(m.env)),
		MacroBody:      toJSONFlat(&m.body),
		MacroName:      m.name,
		HasGlobalSpans: jsonGlobals{m.def, m.call, m.mixed},
		SpanDataTable:  nonNil(m.spanTable),
	}
	for i, kv := range m.env {
		j.Env[i] = [2]string{kv.Name, kv.Value}
	}
	if m.hasCurrent {
		j.CurrentDir = &m.cwd
	}
	if m.attrs != nil {
		j.Attributes = toJSONFlat(m.attrs)
	}
	return json.Marshal(map[string]*jsonExpand{"ExpandMacro": &j})
}

// jsonResponse splits an externally tagged Response into tag and payload.
func jsonResponse(line []byte) (string, json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(line, &m); err != nil {
		return "", nil, err
	}
	if len(m) != 1 {
		return "", nil, fmt.Errorf("malformed response %.200s", line)
	}
	for k, v := range m {
		return k, v, nil
	}
	panic("unreachable")
}

type jsonResult struct {
	Ok  json.RawMessage `json:"Ok"`
	Err *string         `json:"Err"`
}

func jsonListResult(payload json.RawMessage) ([]Macro, string, error) {
	var r jsonResult
	if err := json.Unmarshal(payload, &r); err != nil {
		return nil, "", err
	}
	if r.Err != nil {
		if *r.Err == "" {
			return nil, "unknown error", nil
		}
		return nil, *r.Err, nil
	}
	var pairs [][2]string
	if err := json.Unmarshal(r.Ok, &pairs); err != nil {
		return nil, "", err
	}
	ms := make([]Macro, len(pairs))
	for i, p := range pairs {
		ms[i].Name = p[0]
		switch p[1] {
		case "CustomDerive":
			ms[i].Kind = MacroDerive
		case "Attr":
			ms[i].Kind = MacroAttr
		case "FuncLike", "Bang":
			ms[i].Kind = MacroBang
		default:
			return nil, "", fmt.Errorf("unknown proc macro kind %q", p[1])
		}
	}
	return ms, "", nil
}

func jsonExpandResult(payload json.RawMessage) (expandResp, string, bool, error) {
	var r jsonResult
	if err := json.Unmarshal(payload, &r); err != nil {
		return expandResp{}, "", false, err
	}
	if r.Err != nil {
		return expandResp{}, *r.Err, true, nil
	}
	var ok struct {
		Tree          jsonFlat `json:"tree"`
		SpanDataTable []uint32 `json:"span_data_table"`
	}
	if err := json.Unmarshal(r.Ok, &ok); err != nil {
		return expandResp{}, "", false, err
	}
	return expandResp{tree: ok.Tree.flat(), spanTable: ok.SpanDataTable}, "", false, nil
}
