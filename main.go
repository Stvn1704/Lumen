package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	mr "math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var u = syscall.NewLazyDLL("user32.dll")
var g = syscall.NewLazyDLL("gdi32.dll")
var k = syscall.NewLazyDLL("kernel32.dll")
var o = syscall.NewLazyDLL("ole32.dll")
var a = syscall.NewLazyDLL("oleaut32.dll")
var dlg = syscall.NewLazyDLL("comdlg32.dll")
var shell = syscall.NewLazyDLL("shell32.dll")
var crypt = syscall.NewLazyDLL("crypt32.dll")
var winmm = syscall.NewLazyDLL("winmm.dll")
var mfplat = syscall.NewLazyDLL("mfplat.dll")
var mfreadwrite = syscall.NewLazyDLL("mfreadwrite.dll")

//go:uintptrescapes
func call(d *syscall.LazyDLL, n string, x ...uintptr) uintptr {
	r, _, _ := d.NewProc(n).Call(x...)
	return r
}

var stringsMu sync.Mutex
var stringsRing [256]*uint16
var stringsPos int

func str(s string) uintptr {
	p, _ := syscall.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", ""))
	stringsMu.Lock()
	stringsRing[stringsPos] = p
	stringsPos = (stringsPos + 1) % len(stringsRing)
	stringsMu.Unlock()
	return uintptr(unsafe.Pointer(p))
}

//go:uintptrescapes
func com(p uintptr, n int, args ...uintptr) uintptr {
	if p == 0 {
		return 0x80004003
	}
	vt := *(*uintptr)(unsafe.Pointer(p))
	f := *(*uintptr)(unsafe.Pointer(vt + uintptr(n)*8))
	r, _, _ := syscall.SyscallN(f, append([]uintptr{p}, args...)...)
	return r
}
func failed(r uintptr) bool { return int32(r) < 0 }

type guid struct {
	A    uint32
	B, C uint16
	D    [8]byte
}

func G(s string) guid {
	var v guid
	call(o, "CLSIDFromString", str(s), uintptr(unsafe.Pointer(&v)))
	return v
}
func create(c, i string) uintptr {
	cl, in := G(c), G(i)
	var p uintptr
	call(o, "CoCreateInstance", uintptr(unsafe.Pointer(&cl)), 0, 23, uintptr(unsafe.Pointer(&in)), uintptr(unsafe.Pointer(&p)))
	return p
}

type variant struct {
	VT, R1, R2, R3 uint16
	V, W           uint64
}
type dp struct {
	Args, Named unsafe.Pointer
	N, NN       uint32
}

func bstr(s string) variant { return variant{VT: 8, V: uint64(call(a, "SysAllocString", str(s)))} }
func vi(i int) variant      { return variant{VT: 3, V: uint64(uint32(i))} }
func vd(f float64) variant  { return variant{VT: 5, V: math.Float64bits(f)} }
func invoke(p uintptr, name string, flags uintptr, args ...variant) variant {
	var ret variant
	if p == 0 {
		return ret
	}
	var z guid
	var id int32
	n, _ := syscall.UTF16PtrFromString(name)
	if failed(com(p, 5, uintptr(unsafe.Pointer(&z)), uintptr(unsafe.Pointer(&n)), 1, 0, uintptr(unsafe.Pointer(&id)))) {
		return ret
	}
	var d dp
	for i, j := 0, len(args)-1; i < j; i, j = i+1, j-1 {
		args[i], args[j] = args[j], args[i]
	}
	if len(args) > 0 {
		d.Args = unsafe.Pointer(&args[0])
		d.N = uint32(len(args))
	}
	named := int32(-3)
	if flags == 4 {
		d.Named = unsafe.Pointer(&named)
		d.NN = 1
	}
	com(p, 6, uintptr(id), uintptr(unsafe.Pointer(&z)), 0, flags, uintptr(unsafe.Pointer(&d)), uintptr(unsafe.Pointer(&ret)), 0, 0)
	for i := range args {
		call(a, "VariantClear", uintptr(unsafe.Pointer(&args[i])))
	}
	return ret
}
func num(v variant) float64 {
	if v.VT == 5 {
		return math.Float64frombits(v.V)
	}
	return float64(int32(v.V))
}
func prop(p uintptr, n string) variant   { return invoke(p, n, 2) }
func put(p uintptr, n string, v variant) { invoke(p, n, 4, v) }
func method(p uintptr, n string)         { invoke(p, n, 1) }
func obj(p uintptr, n string) uintptr    { return uintptr(prop(p, n).V) }

var player, controls, settings, meter, soloMeter uintptr
var audioDevice uintptr

func initAudio() {
	player = create("{6BF52A52-394A-11D3-B153-00C04F79FAA6}", "{00020400-0000-0000-C000-000000000046}")
	controls = obj(player, "controls")
	settings = obj(player, "settings")
	put(settings, "volume", vi(cfg.Volume))
	en := create("{BCDE0395-E52F-467C-8E3D-C4579291692E}", "{A95664D2-9614-4F35-A746-DE8DB63617E6}")
	if en != 0 {
		var dev uintptr
		com(en, 4, 0, 1, uintptr(unsafe.Pointer(&dev)))
		if dev != 0 {
			ig := G("{C02216F6-8C67-4B5B-9D00-D008E73E0064}")
			com(dev, 3, uintptr(unsafe.Pointer(&ig)), 23, 0, uintptr(unsafe.Pointer(&meter)))
			audioDevice = dev
		}
		com(en, 2)
	}
}
func peak() float32 {
	var f float32
	if meter != 0 {
		com(meter, 3, uintptr(unsafe.Pointer(&f)))
	}
	return f
}
func duration() float64 {
	v := prop(player, "currentMedia")
	if v.V == 0 {
		return 0
	}
	d := num(prop(uintptr(v.V), "duration"))
	call(a, "VariantClear", uintptr(unsafe.Pointer(&v)))
	return d
}

type Track struct {
	Path, Name, Artist, Cover, Playlist string
	Fav                                 bool
}
type VizProfile struct {
	Height, Gain, Smooth, Threshold, Gap, Stroke int
	Color                                        string
	Rotate                                       bool
}

var vizStyles = []string{"Barras", "Onda", "Simétrico", "Pulsos", "Circular", "Circular radial", "Desactivado"}

func defaultViz(style string) VizProfile {
	switch style {
	case "Onda":
		return VizProfile{Height: 65, Gain: 175, Smooth: 20, Threshold: 45, Gap: 2, Stroke: 2}
	case "Simétrico":
		return VizProfile{Height: 80, Gain: 150, Smooth: 55, Threshold: 50, Gap: 2, Stroke: 3}
	case "Pulsos":
		return VizProfile{Height: 65, Gain: 150, Smooth: 25, Threshold: 45, Gap: 2, Stroke: 2}
	case "Circular":
		return VizProfile{Height: 80, Gain: 150, Smooth: 55, Threshold: 50, Gap: 2, Stroke: 2, Rotate: true}
	case "Circular radial":
		return VizProfile{Height: 85, Gain: 175, Smooth: 55, Threshold: 50, Gap: 2, Stroke: 2, Rotate: false}
	case "Desactivado":
		return VizProfile{Height: 40, Gain: 150, Smooth: 50, Threshold: 45, Gap: 2, Stroke: 2}
	default:
		return VizProfile{Height: 75, Gain: 150, Smooth: 45, Threshold: 50, Gap: 2, Stroke: 3}
	}
}
func isCircular(style string) bool { return style == "Circular" || style == "Circular radial" }
func knownViz(style string) bool {
	for _, v := range vizStyles {
		if style == v {
			return true
		}
	}
	return false
}
func normalizeViz(p VizProfile) VizProfile {
	p.Height = max(25, min(90, p.Height))
	p.Gain = max(50, min(400, p.Gain))
	p.Smooth = max(0, min(90, p.Smooth))
	p.Threshold = max(35, min(80, p.Threshold))
	p.Gap = max(1, min(8, p.Gap))
	p.Stroke = max(1, min(4, p.Stroke))
	return p
}
func activeViz() VizProfile {
	return VizProfile{cfg.VizHeight, cfg.VizGain, cfg.VizSmooth, cfg.VizThreshold, cfg.VizGap, cfg.VizStroke, cfg.VizColor, cfg.VizRotate}
}
func applyViz(p VizProfile) {
	p = normalizeViz(p)
	cfg.VizHeight, cfg.VizGain, cfg.VizSmooth, cfg.VizThreshold, cfg.VizGap, cfg.VizStroke, cfg.VizColor, cfg.VizRotate = p.Height, p.Gain, p.Smooth, p.Threshold, p.Gap, p.Stroke, p.Color, p.Rotate
}
func initVizProfiles(legacy bool) {
	if !knownViz(cfg.Viz) {
		cfg.Viz = "Barras"
	}
	if cfg.VizProfiles == nil {
		if legacy {
			p := activeViz()
			cfg.PreviousViz = &p
			cfg.PreviousVizStyle = cfg.Viz
		}
		cfg.VizProfiles = make(map[string]VizProfile)
	}
	for _, v := range vizStyles {
		if _, ok := cfg.VizProfiles[v]; !ok {
			cfg.VizProfiles[v] = defaultViz(v)
		}
	}
	applyViz(cfg.VizProfiles[cfg.Viz])
}
func switchViz(style string) {
	if !knownViz(style) || style == cfg.Viz {
		return
	}
	cfg.VizProfiles[cfg.Viz] = activeViz()
	cfg.Viz = style
	applyViz(cfg.VizProfiles[style])
	vizAngle = 0
	save()
}
func resetViz() { applyViz(defaultViz(cfg.Viz)); vizAngle = 0; save() }

type Config struct {
	Bg, Panel, Accent, FG, Font, Viz, Sound, Client         string
	VizColor                                                string
	VizProfiles                                             map[string]VizProfile `json:",omitempty"`
	VizRotate                                               bool
	PreviousViz                                             *VizProfile `json:",omitempty"`
	PreviousVizStyle                                        string      `json:",omitempty"`
	Source                                                  string
	VizHeight, VizGain                                      int
	VizSmooth, VizThreshold, VizGap, VizStroke, TouchVolume int
	EQ                                                      [8]int
	AlwaysOnTop                                             bool
	Size, Volume                                            int
	SPVolume                                                int
	SPVolumeSet                                             bool
	LocalLastVolume, SPLastVolume                           int
	Tracks                                                  []Track
	Lists                                                   []string
	Shuffle, Repeat                                         bool
}

var cfg = Config{Bg: "#101018", Panel: "#1b1b28", Accent: "#ad92ff", FG: "#f5f2ff", Font: "Segoe UI", Size: 18, Volume: 80, Viz: "Barras", VizHeight: 70, VizGain: 200, VizSmooth: 50, VizThreshold: 58, VizGap: 2, VizStroke: 2, TouchVolume: 35, Sound: "Silencio"}
var dataDir string

func save() {
	if cfg.VizProfiles != nil {
		cfg.VizProfiles[cfg.Viz] = activeViz()
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	tmp := filepath.Join(dataDir, "config.json.tmp")
	if os.WriteFile(tmp, b, 0600) == nil {
		os.Rename(tmp, filepath.Join(dataDir, "config.json"))
	}
}
func load() {
	d, _ := os.UserConfigDir()
	dataDir = filepath.Join(d, "Lumen")
	os.MkdirAll(dataDir, 0700)
	b, e := os.ReadFile(filepath.Join(dataDir, "config.json"))
	if e == nil {
		json.Unmarshal(b, &cfg)
	}
	for i := range cfg.EQ {
		cfg.EQ[i] = max(-12, min(12, cfg.EQ[i]))
	}
	cfg.Volume = max(0, min(100, cfg.Volume))
	if !cfg.SPVolumeSet {
		cfg.SPVolume = cfg.Volume
		cfg.SPVolumeSet = true
	}
	cfg.SPVolume = max(0, min(100, cfg.SPVolume))
	initVizProfiles(e == nil)
	if cfg.Sound == "Digital" {
		cfg.Sound = "Ambient"
	}
}

var hwnd, edit uintptr
var view = "Biblioteca"
var sourceSpotify bool
var localView = "Biblioteca"
var sideScroll int
var profileName string
var profileImage image.Image
var profileBusy bool
var profileTried bool
var profileGeneration int
var searchGeneration int

const sidebarWidth = 240

var current = -1
var scroll int
var status = "Añade tus archivos o conecta Spotify."
var spotifyMode bool
var mouseHit, downHit Rect
var pressed bool
var editFont uintptr
var editFontKey string
var immersive, chromeVisible, fullscreen bool
var settingsTab = 0
var vizRect Rect
var savedWindow Rect
var editBrush uintptr
var editBrushColor string
var wasMax bool
var ticks int
var wasPlaying bool
var cover image.Image
var coverKey string

func invalidate() {
	call(u, "InvalidateRect", hwnd, 0, 0)
	if edit != 0 && editBrushColor != cfg.Panel {
		call(u, "InvalidateRect", edit, 0, 1)
	}
}
func setStatus(s string) { status = s; invalidate() }
func editText() string {
	n := int(call(u, "GetWindowTextLengthW", edit))
	b := make([]uint16, n+1)
	call(u, "GetWindowTextW", edit, uintptr(unsafe.Pointer(&b[0])), uintptr(n+1))
	return strings.TrimSpace(syscall.UTF16ToString(b))
}
func setEdit(s string)          { call(u, "SetWindowTextW", edit, str(s)) }
func fileTitle(s string) string { b := filepath.Base(s); return strings.TrimSuffix(b, filepath.Ext(b)) }
func addTrack(p string) {
	for _, t := range cfg.Tracks {
		if t.Path == p {
			return
		}
	}
	n := fileTitle(p)
	if strings.HasPrefix(p, "http") {
		n = p
	}
	t := Track{Path: p, Name: n}
	if !strings.HasPrefix(p, "http") {
		title, artist, _ := tags(p, false)
		if title != "" {
			t.Name = title
		}
		t.Artist = artist
	}
	if view != "Biblioteca" && view != "Favoritos" && view != "Spotify" && view != "Personalizar" {
		t.Playlist = view
	}
	cfg.Tracks = append(cfg.Tracks, t)
}
func isAudio(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".mp3", ".flac", ".wav", ".m4a", ".aac", ".wma", ".ogg", ".opus":
		return true
	}
	return false
}
func addPaths(ps []string) {
	for _, p := range ps {
		if st, e := os.Stat(p); e == nil && st.IsDir() {
			filepath.WalkDir(p, func(path string, d os.DirEntry, e error) error {
				if e == nil && !d.IsDir() && isAudio(path) {
					addTrack(path)
				}
				return nil
			})
		} else if isAudio(p) {
			addTrack(p)
		}
	}
	save()
	setStatus(fmt.Sprintf("%d canciones en la biblioteca", len(cfg.Tracks)))
}
func shown() []int {
	q := ""
	if view == localView {
		q = strings.ToLower(editText())
	}
	for _, p := range cfg.Lists {
		if strings.ToLower(p) == q {
			q = ""
			break
		}
	}
	var out []int
	for i, t := range cfg.Tracks {
		if localView == "Favoritos" && !t.Fav {
			continue
		}
		if localView != "Biblioteca" && localView != "Favoritos" && t.Playlist != localView {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(t.Name+" "+t.Artist), q) {
			continue
		}
		out = append(out, i)
	}
	return out
}
func playTrack(i int) {
	if i < 0 || i >= len(cfg.Tracks) {
		return
	}
	if player == 0 {
		setStatus("Windows Media Player no está disponible.")
		return
	}
	if spotifyMode {
		spAction("PUT", "/me/player/pause", nil)
	}
	spotifyMode = false
	current = i
	coverKey = ""
	wasPlaying = false
	startLocalEQ(i, 0, true)
}
func nextTrack(delta int) {
	l := shown()
	if len(l) == 0 {
		for i := range cfg.Tracks {
			l = append(l, i)
		}
	}
	if len(l) == 0 {
		return
	}
	at := 0
	for j, x := range l {
		if x == current {
			at = j
			break
		}
	}
	if cfg.Shuffle && len(l) > 1 {
		at = (at + 1 + mr.Intn(len(l)-1)) % len(l)
	} else {
		at = (at + delta + len(l)) % len(l)
	}
	playTrack(l[at])
}
func playing() bool { return num(prop(player, "playState")) == 3 }
func toggle() {
	if eqPreparing && !spotifyMode && !eqKeepPlaying {
		setStatus("Preparando audio local. Espera a que termine o elige otra canción.")
		return
	}
	if spotifyMode || view == "Spotify" {
		spotifyMode = true
		if spNow.IsPlaying {
			spAction("PUT", "/me/player/pause", nil)
		} else {
			spAction("PUT", "/me/player/play", nil)
		}
		return
	}
	if current < 0 {
		l := shown()
		if len(l) > 0 {
			playTrack(l[0])
		}
		return
	}
	if playing() {
		method(controls, "pause")
	} else {
		method(controls, "play")
	}
}
func decodeText(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	enc := b[0]
	b = b[1:]
	if enc == 1 || enc == 2 {
		be := enc == 2
		if len(b) >= 2 && b[0] == 0xfe && b[1] == 0xff {
			be = true
			b = b[2:]
		} else if len(b) >= 2 && b[0] == 0xff && b[1] == 0xfe {
			b = b[2:]
		}
		var s []uint16
		for len(b) >= 2 {
			var x uint16
			if be {
				x = binary.BigEndian.Uint16(b)
			} else {
				x = binary.LittleEndian.Uint16(b)
			}
			if x == 0 {
				break
			}
			s = append(s, x)
			b = b[2:]
		}
		return syscall.UTF16ToString(s)
	}
	return strings.Trim(string(b), "\x00 ")
}
func syn(b []byte) int {
	return int(b[0]&127)<<21 | int(b[1]&127)<<14 | int(b[2]&127)<<7 | int(b[3]&127)
}
func tags(p string, wantCover bool) (title, artist string, img image.Image) {
	f, e := os.Open(p)
	if e != nil {
		return
	}
	defer f.Close()
	head := make([]byte, 10)
	n, _ := io.ReadFull(f, head)
	if n < 10 {
		return
	}
	f.Seek(0, 0)
	var b []byte
	if string(head[:3]) == "ID3" {
		b, _ = io.ReadAll(io.LimitReader(f, int64(min(12<<20, 10+syn(head[6:10])))))
	} else if string(head[:4]) == "fLaC" {
		b = append(b, head[:4]...)
		f.Seek(4, 0)
		for len(b) < 12<<20 {
			var h [4]byte
			if _, e := io.ReadFull(f, h[:]); e != nil {
				break
			}
			n := int(h[1])<<16 | int(h[2])<<8 | int(h[3])
			if n > 12<<20-len(b)-4 {
				break
			}
			buf := make([]byte, n)
			if _, e := io.ReadFull(f, buf); e != nil {
				break
			}
			b = append(b, h[:]...)
			b = append(b, buf...)
			if h[0]&128 != 0 {
				break
			}
		}
	} else {
		return
	}
	if len(b) < 10 {
		return
	}
	if string(b[:3]) == "ID3" && (b[3] == 3 || b[3] == 4) {
		end := min(len(b), 10+syn(b[6:10]))
		for i := 10; i+10 <= end; {
			id := string(b[i : i+4])
			n := int(binary.BigEndian.Uint32(b[i+4 : i+8]))
			if b[3] == 4 {
				n = syn(b[i+4 : i+8])
			}
			i += 10
			if n <= 0 || n > end-i {
				break
			}
			v := b[i : i+n]
			i += n
			switch id {
			case "TIT2":
				title = decodeText(v)
			case "TPE1":
				artist = decodeText(v)
			case "APIC":
				if !wantCover {
					continue
				}
				for _, mark := range [][]byte{{0xff, 0xd8, 0xff}, {0x89, 0x50, 0x4e, 0x47}} {
					if j := bytes.Index(v, mark); j >= 0 {
						img = decodeImage(v[j:])
						break
					}
				}
			}
		}
	} else if string(b[:4]) == "fLaC" {
		for i := 4; i+4 <= len(b); {
			typ := b[i] & 127
			last := b[i]&128 != 0
			n := int(b[i+1])<<16 | int(b[i+2])<<8 | int(b[i+3])
			i += 4
			if n > len(b)-i {
				break
			}
			v := b[i : i+n]
			i += n
			if typ == 6 && wantCover {
				for _, mark := range [][]byte{{0xff, 0xd8, 0xff}, {0x89, 0x50, 0x4e, 0x47}} {
					if j := bytes.Index(v, mark); j >= 0 {
						img = decodeImage(v[j:])
						break
					}
				}
			}
			if typ == 4 && len(v) >= 8 {
				pos := 4 + int(binary.LittleEndian.Uint32(v[:4]))
				if pos >= 4 && pos+4 <= len(v) {
					cnt := int(binary.LittleEndian.Uint32(v[pos:]))
					pos += 4
					for j := 0; j < cnt && pos+4 <= len(v); j++ {
						ln := int(binary.LittleEndian.Uint32(v[pos:]))
						pos += 4
						if ln < 0 || ln > len(v)-pos {
							break
						}
						s := string(v[pos : pos+ln])
						pos += ln
						if strings.HasPrefix(strings.ToUpper(s), "TITLE=") {
							title = s[6:]
						}
						if strings.HasPrefix(strings.ToUpper(s), "ARTIST=") {
							artist = s[7:]
						}
					}
				}
			}
			if last {
				break
			}
		}
	}
	return
}
func decodeImage(b []byte) image.Image {
	c, _, e := image.DecodeConfig(bytes.NewReader(b))
	if e != nil || c.Width <= 0 || c.Height <= 0 || int64(c.Width)*int64(c.Height) > 20000000 {
		return nil
	}
	im, _, _ := image.Decode(bytes.NewReader(b))
	return im
}
func loadCover() {
	if current < 0 || current >= len(cfg.Tracks) {
		return
	}
	t := cfg.Tracks[current]
	key := t.Path + t.Cover
	if coverKey == key {
		return
	}
	coverKey = key
	cover = nil
	if t.Cover != "" {
		f, e := os.Open(t.Cover)
		if e == nil {
			b, _ := io.ReadAll(io.LimitReader(f, 20<<20))
			f.Close()
			cover = decodeImage(b)
		}
	} else {
		_, _, cover = tags(t.Path, true)
	}
}

type ofn struct {
	Size                                     uint32
	Owner, Instance                          uintptr
	Filter, Custom                           unsafe.Pointer
	MaxCustom, FilterIndex                   uint32
	File                                     unsafe.Pointer
	MaxFile                                  uint32
	FileTitle                                uintptr
	MaxTitle                                 uint32
	InitialDir, Title                        uintptr
	Flags                                    uint32
	FileOffset, FileExtension                uint16
	DefExt, LParam, Hook, Template, Reserved uintptr
	ReservedInt, FlagsEx                     uint32
}

func chooseFiles(img bool) []string {
	b := make([]uint16, 32768)
	filter := "Audio\x00*.mp3;*.flac;*.wav;*.m4a;*.aac;*.wma;*.ogg;*.opus\x00Todos\x00*.*\x00\x00"
	flags := uint32(0x80000 | 0x1000 | 0x800 | 0x200)
	if img {
		filter = "Imágenes\x00*.png;*.jpg;*.jpeg\x00\x00"
		flags &^= 0x200
	}
	ft := syscall.StringToUTF16(strings.ReplaceAll(filter, "\x00", "|"))
	for i := range ft {
		if ft[i] == '|' {
			ft[i] = 0
		}
	}
	d := ofn{Owner: hwnd, Filter: unsafe.Pointer(&ft[0]), File: unsafe.Pointer(&b[0]), MaxFile: uint32(len(b)), Flags: flags}
	d.Size = uint32(unsafe.Sizeof(d))
	if call(dlg, "GetOpenFileNameW", uintptr(unsafe.Pointer(&d))) == 0 {
		return nil
	}
	var l []string
	start := 0
	for i, x := range b {
		if x == 0 {
			if i == start {
				break
			}
			l = append(l, syscall.UTF16ToString(b[start:i]))
			start = i + 1
		}
	}
	if len(l) > 1 {
		for i := 1; i < len(l); i++ {
			l[i] = filepath.Join(l[0], l[i])
		}
		l = l[1:]
	}
	return l
}
func rgb(s string) uintptr {
	n, _ := strconv.ParseUint(strings.TrimPrefix(s, "#"), 16, 32)
	return uintptr((n>>16)&255 | n&0xff00 | (n&255)<<16)
}
func hexColor(c uintptr) string { return fmt.Sprintf("#%02x%02x%02x", c&255, (c>>8)&255, (c>>16)&255) }

type cc struct {
	Size                 uint32
	Owner, Instance      uintptr
	Result               uint32
	Custom               unsafe.Pointer
	Flags                uint32
	Data, Hook, Template uintptr
}

func colorPick(s *string) {
	var custom [16]uint32
	c := cc{Owner: hwnd, Result: uint32(rgb(*s)), Custom: unsafe.Pointer(&custom[0]), Flags: 3}
	c.Size = uint32(unsafe.Sizeof(c))
	if call(dlg, "ChooseColorW", uintptr(unsafe.Pointer(&c))) != 0 {
		*s = hexColor(uintptr(c.Result))
		save()
		invalidate()
	}
}

type Rect struct{ L, T, R, B int32 }
type hit struct {
	r  Rect
	fn func()
}

var hits []hit
var W, H int
var dc uintptr

func rc(x, y, w, h int) Rect { return Rect{int32(x), int32(y), int32(x + w), int32(y + h)} }
func fill(x, y, w, h int, c string) {
	if w <= 0 || h <= 0 {
		return
	}
	r := rc(x, y, w, h)
	br := call(g, "CreateSolidBrush", rgb(c))
	call(u, "FillRect", dc, uintptr(unsafe.Pointer(&r)), br)
	call(g, "DeleteObject", br)
}
func text(x, y, w, h int, s, c string, size int, bold bool, center bool) {
	if w <= 0 || h <= 0 {
		return
	}
	if size < 13 {
		size = 13
	}
	weight := uintptr(400)
	if bold {
		weight = 600
	}
	f := call(g, "CreateFontW", uintptr(-size), 0, 0, 0, weight, 0, 0, 0, 1, 0, 0, 4, 0, str(cfg.Font))
	old := call(g, "SelectObject", dc, f)
	call(g, "SetBkMode", dc, 1)
	call(g, "SetTextColor", dc, rgb(c))
	r := rc(x, y, w, h)
	flags := uintptr(0x20 | 0x4 | 0x8000 | 0x800)
	if center {
		flags |= 1
	}
	call(u, "DrawTextW", dc, str(s), ^uintptr(0), uintptr(unsafe.Pointer(&r)), flags)
	call(g, "SelectObject", dc, old)
	call(g, "DeleteObject", f)
}
func button(x, y, w, h int, s string, active bool, fn func()) {
	c := cfg.Panel
	fg := cfg.FG
	if active {
		c = cfg.Accent
		fg = "#101018"
	}
	if w <= 0 || h <= 0 {
		return
	}
	r := rc(x, y, w, h)
	hovered := mouseHit == r
	if hovered {
		c = mixColor(c, cfg.Accent, 0.24)
	}
	if pressed && downHit == r && hovered {
		c = mixColor(c, cfg.Accent, 0.65)
		if active {
			c = mixColor(c, cfg.Bg, 0.27)
		}
	}
	brush := call(g, "CreateSolidBrush", rgb(c))
	oldB := call(g, "SelectObject", dc, brush)
	oldP := call(g, "SelectObject", dc, call(g, "GetStockObject", 8))
	call(g, "RoundRect", dc, uintptr(x), uintptr(y), uintptr(x+w), uintptr(y+h), 8, 8)
	call(g, "SelectObject", dc, oldP)
	call(g, "SelectObject", dc, oldB)
	call(g, "DeleteObject", brush)
	if active {
		v := rgb(c)
		if (v&255)*299+((v>>8)&255)*587+((v>>16)&255)*114 < 128000 {
			fg = "#ffffff"
		}
	}
	if s == "@expand" || s == "@collapse" {
		drawExpandIcon(x+w/2, y+h/2, fg, s == "@collapse")
	} else if strings.HasPrefix(s, "@transport-") {
		drawTransportIcon(x+w/2, y+h/2, strings.TrimPrefix(s, "@transport-"), fg)
	} else {
		fs := cfg.Size
		if w < 100 {
			fs = min(fs, 14)
		}
		text(x+5, y, w-10, h, s, fg, fs, false, true)
	}
	if hovered {
		fill(x+5, y+h-2, max(0, w-10), 1, cfg.Accent)
	}
	hits = append(hits, hit{rc(x, y, w, h), fn})
}
func region(x, y, w, h int, fn func()) {
	r := rc(x, y, w, h)
	hits = append(hits, hit{r, fn})
	if r == mouseHit && w > 12 && h > 10 {
		c := mixColor(cfg.Panel, cfg.Accent, .55)
		if pressed && downHit == r {
			c = cfg.Accent
		}
		fill(x+2, y+h-1, w-4, 1, c)
	}
}
func switchView(v string) {
	spQueueView = false
	volumeOpen = false
	setKeyMode(false)
	view = v
	scroll = 0
	setEdit("")
	if v == "Spotify" {
		sourceSpotify = true
		if spAccess != "" && len(spLists) == 0 && !spListsBusy {
			fetchPlaylists()
		}
	}
	if v != "Spotify" && v != "Personalizar" {
		sourceSpotify = false
		localView = v
	}
	if v == "Personalizar" && sourceSpotify && !profileTried {
		fetchProfile()
	}
	invalidate()
}
func switchSource(spotify bool) {
	if sourceSpotify != spotify {
		sideScroll = 0
	}
	if spotify {
		cfg.Source = "spotify"
	} else {
		cfg.Source = "local"
	}
	save()
	if spotify {
		switchView("Spotify")
	} else {
		switchView(localView)
	}
}
func showAccount() { switchView("Personalizar"); settingsTab = 5; invalidate() }
func showSearch() {
	switchView("Spotify")
	detailURI = ""
	detailGeneration++
	searchGeneration++
	spListMode = false
	spResults = nil
	scroll = 0
	setEdit("")
	call(u, "SetFocus", edit)
	invalidate()
}
func drawSidebar() {
	fill(0, 0, sidebarWidth, H, cfg.Panel)
	text(16, 39, sidebarWidth-32, 40, "L Ú M E N", cfg.Accent, 26, true, false)
	text(16, 78, sidebarWidth-32, 23, "FUENTE DE AUDIO", cfg.FG, 12, true, false)
	button(12, 105, 102, 35, "Local", !sourceSpotify, func() { switchSource(false) })
	button(119, 105, 109, 35, "Spotify", sourceSpotify, func() { switchSource(true) })
	fill(14, 150, sidebarWidth-28, 1, mixColor(cfg.Panel, cfg.FG, .15))
	y := 160
	if sourceSpotify {
		button(12, y, sidebarWidth-24, 36, "Buscar música", view == "Spotify" && !spQueueView && !spListMode && detailURI == "", showSearch)
		y += 43
		button(12, y, sidebarWidth-24, 34, "Mis playlists", view == "Spotify" && !spQueueView && spListMode && detailURI == "", func() { switchView("Spotify"); fetchPlaylists() })
		y += 43
		button(12, y, sidebarWidth-24, 34, "Cola de reproducción", view == "Spotify" && spQueueView, showSPQueue)
		y += 43
		text(16, y, sidebarWidth-32, 25, "TUS PLAYLISTS", cfg.Accent, 13, true, false)
		y += 29
		rows := max(0, (H-147-y)/34)
		sideScroll = min(sideScroll, max(0, len(spLists)-rows))
		for i := sideScroll; i < len(spLists) && i < sideScroll+rows; i++ {
			p := spLists[i]
			yy := y + (i-sideScroll)*34
			button(12, yy, sidebarWidth-24, 30, p.Name, view == "Spotify" && !spQueueView && detailURI == p.URI, func() { switchView("Spotify"); openPlaylist(p.URI, p.Name) })
		}
		if len(spLists) == 0 {
			text(16, y, sidebarWidth-32, 28, "Sin listas cargadas", cfg.FG, 13, false, false)
		}
	} else {
		for _, v := range []string{"Biblioteca", "Favoritos"} {
			v := v
			button(12, y, sidebarWidth-24, 36, v, view == v, func() { switchView(v) })
			y += 43
		}
		button(12, y, sidebarWidth-24, 32, "+ Playlist", false, createLocalPlaylist)
		y += 40
		if len(cfg.Lists) > 0 {
			text(16, y, sidebarWidth-32, 24, "TUS PLAYLISTS", cfg.Accent, 13, true, false)
			y += 28
		}
		rows := max(0, (H-147-y)/34)
		sideScroll = min(sideScroll, max(0, len(cfg.Lists)-rows))
		for i := sideScroll; i < len(cfg.Lists) && i < sideScroll+rows; i++ {
			v := cfg.Lists[i]
			button(12, y+(i-sideScroll)*34, sidebarWidth-24, 30, v, view == v, func() { switchView(v) })
		}
	}
	button(12, H-132, sidebarWidth-24, 36, "Configuración", view == "Personalizar", func() { switchView("Personalizar"); settingsTab = 5 })
}

func fmtTime(s float64) string {
	if s < 0 || math.IsNaN(s) {
		s = 0
	}
	return fmt.Sprintf("%d:%02d", int(s)/60, int(s)%60)
}

var clickX int
var cachedCover image.Image
var cachedSize int
var cachedPixels []byte
var lastEditRect Rect
var lastHint string

func drawCover(x, y, w int, im image.Image) {
	fill(x, y, w, w, cfg.Panel)
	if im == nil {
		cachedCover = nil
		cachedPixels = nil
		cachedSize = 0
		text(x, y, w, w, "♫", cfg.Accent, 90, true, true)
		return
	}
	sz := min(768, max(im.Bounds().Dx(), im.Bounds().Dy()))
	sz = max(1, sz)
	if cachedCover != im || cachedSize != sz {
		pix := make([]byte, sz*sz*4)
		b := im.Bounds()
		for yy := 0; yy < sz; yy++ {
			for xx := 0; xx < sz; xx++ {
				r, g, b1, _ := im.At(b.Min.X+xx*b.Dx()/sz, b.Min.Y+yy*b.Dy()/sz).RGBA()
				i := (yy*sz + xx) * 4
				pix[i] = byte(b1 >> 8)
				pix[i+1] = byte(g >> 8)
				pix[i+2] = byte(r >> 8)
			}
		}
		cachedCover, cachedSize, cachedPixels = im, sz, pix
	}
	pix := cachedPixels
	var bi [40]byte
	binary.LittleEndian.PutUint32(bi[:], 40)
	binary.LittleEndian.PutUint32(bi[4:], uint32(sz))
	binary.LittleEndian.PutUint32(bi[8:], uint32(-sz))
	binary.LittleEndian.PutUint16(bi[12:], 1)
	binary.LittleEndian.PutUint16(bi[14:], 32)
	call(g, "SetStretchBltMode", dc, 4)
	call(g, "SetBrushOrgEx", dc, 0, 0, 0)
	call(g, "StretchDIBits", dc, uintptr(x), uintptr(y), uintptr(w), uintptr(w), 0, 0, uintptr(sz), uintptr(sz), uintptr(unsafe.Pointer(&pix[0])), uintptr(unsafe.Pointer(&bi[0])), 0, 0x00CC0020)
}
func draw() {
	updateEditFont()
	var rr Rect
	call(u, "GetClientRect", hwnd, uintptr(unsafe.Pointer(&rr)))
	W, H = int(rr.R), int(rr.B)
	hits = nil
	eqSliders = nil
	vizRect = Rect{}
	fill(0, 0, W, H, cfg.Bg)
	if immersive {
		drawImmersive()
		drawChrome()
		return
	}
	drawSidebar()
	fill(0, H-86, W, 86, cfg.Panel)
	x := sidebarWidth + 18
	right := W - max(285, min(380, W/4))
	cw := max(100, right-x-16)
	heading := view
	sub := "BIBLIOTECA LOCAL"
	if view == "Spotify" {
		sub = "SPOTIFY / TU MÚSICA"
		if spQueueView {
			heading = "Cola de reproducción"
		} else if detailURI != "" {
			heading = "Playlist"
		} else if !spListMode {
			heading = "Buscar en Spotify"
		} else {
			heading = "Mis playlists"
		}
	}
	if view == "Personalizar" {
		heading = "Configuración"
		sub = "LÚMEN / PREFERENCIAS"
	}
	text(x, 34, cw, 25, sub, cfg.Accent, 13, true, false)
	text(x, 57, cw, 35, heading, cfg.FG, 30, true, false)
	er := rc(x, 96, cw, 30)
	if er != lastEditRect {
		lastEditRect = er
		call(u, "MoveWindow", edit, uintptr(x), 96, uintptr(cw), 30, 1)
	}
	showEdit := (view != "Personalizar" && !(view == "Spotify" && spQueueView)) || (view == "Personalizar" && settingsTab == 5 && sourceSpotify)
	visible := call(u, "IsWindowVisible", edit) != 0
	if showEdit && !visible {
		call(u, "ShowWindow", edit, 5)
	} else if !showEdit && visible {
		call(u, "ShowWindow", edit, 0)
	}
	hint := "Buscar en biblioteca / ruta o URL"
	if view == "Spotify" {
		hint = "Buscar canción, artista o pegar enlace"
		if detailURI != "" {
			hint = "Filtrar canciones de esta playlist"
		}
	}
	if view == "Personalizar" {
		hint = "Client ID o clave Soloist"
		if keyMode {
			hint = "Clave privada de Spotify Soloist"
		}
	}
	if hint != lastHint {
		lastHint = hint
		call(u, "SendMessageW", edit, 0x1501, 1, str(hint))
	}
	if view == "Personalizar" {
		drawSettings(x, cw)
	} else if view == "Spotify" {
		drawSpotify(x, cw)
	} else {
		button(x, 130, 105, 34, "+ Archivos", true, func() { addPaths(chooseFiles(false)); setEdit("") })
		button(x+110, 130, 100, 34, "+ Audio web", false, func() {
			v := editText()
			p, e := url.Parse(v)
			if e != nil || p.Host == "" || (p.Scheme != "http" && p.Scheme != "https") {
				setStatus("Pega un enlace directo http(s) al audio en el campo superior.")
				return
			}
			addTrack(v)
			save()
			setEdit("")
			invalidate()
		})
		button(x+215, 130, 90, 34, "Carpeta", false, func() {
			v := editText()
			if v == "" {
				setStatus("Pega la ruta de la carpeta en el campo superior.")
				return
			}
			addPaths([]string{v})
			setEdit("")
		})
		text(x, 169, cw, 25, "Buscar arriba · clic en canción para reproducir", cfg.FG, 12, false, false)
		l := shown()
		rows := max(0, (H-310)/45)
		if scroll > max(0, len(l)-rows) {
			scroll = max(0, len(l)-rows)
		}
		for j := scroll; j < len(l) && j < scroll+rows; j++ {
			i := l[j]
			t := cfg.Tracks[i]
			yy := 200 + (j-scroll)*45
			fill(x, yy, cw, 40, cfg.Panel)
			if i == current && !spotifyMode {
				fill(x, yy, 3, 40, cfg.Accent)
			}
			text(x+9, yy, cw-86, 23, t.Name, cfg.FG, cfg.Size, true, false)
			text(x+9, yy+23, cw-86, 17, t.Artist, cfg.FG, 11, false, false)
			region(x, yy, cw-76, 40, func() { playTrack(i) })
			fav := "♡"
			if t.Fav {
				fav = "♥"
			}
			button(x+cw-70, yy, 32, 40, fav, false, func() { cfg.Tracks[i].Fav = !cfg.Tracks[i].Fav; save(); invalidate() })
			if len(cfg.Lists) > 0 {
				button(x+cw-36, yy, 34, 40, "+", false, func() {
					v := editText()
					for _, p := range cfg.Lists {
						if v == p {
							cfg.Tracks[i].Playlist = p
							save()
							setEdit("")
							setStatus("Añadida a " + p)
							return
						}
					}
					setStatus("Escribe el nombre exacto de la playlist y pulsa +.")
				})
			}
		}
		if len(l) == 0 {
			text(x, 204, cw, 60, "Aún no hay canciones en esta vista.", cfg.FG, cfg.Size, false, false)
		}
	}
	text(x, H-117, cw, 25, status, cfg.Accent, 12, false, false)
	region(x, H-117, cw, 25, func() { call(u, "MessageBoxW", hwnd, str(status), str("Lúmen"), 0) })
	rx := right + 8
	rw := W - rx - 15
	vh := visualHeightFor(rw)
	// The now-playing group is centred in the available vertical space, including the spectrum.
	fixed := 30 + 12 + vh + 6 + 62 + 32
	if !spotifyMode {
		fixed += 34
	}
	sz := max(70, min(rw, H-86-38-fixed-8))
	group := fixed + sz
	top := max(38, 38+(H-86-38-group)/2)
	cx := rx + (rw-sz)/2
	text(rx, top, rw, 27, "REPRODUCIENDO AHORA", cfg.Accent, 13, true, true)
	if !spotifyMode {
		loadCover()
		drawCover(cx, top+30, sz, cover)
	} else {
		drawCover(cx, top+30, sz, spCover)
	}
	vy := top + 30 + sz + 12
	vizRect = rc(rx, vy, rw, vh)
	drawVisualizer(rx, vy, rw, vh)
	name, artist := "Selecciona una canción", ""
	if spotifyMode {
		name, artist = spNow.Item.Name, spNow.Item.artist()
	} else if current >= 0 && current < len(cfg.Tracks) {
		name, artist = cfg.Tracks[current].Name, cfg.Tracks[current].Artist
	}
	yy := vy + vh + 6
	text(rx, yy, rw, 32, name, cfg.FG, cfg.Size+3, true, true)
	text(rx, yy+32, rw, 25, artist, cfg.FG, 15, false, true)
	yy += 62
	if !spotifyMode {
		button(rx+max(0, (rw-150)/2), yy, 150, 30, "Cambiar portada", false, func() {
			if current >= 0 {
				if f := chooseFiles(true); len(f) > 0 {
					cfg.Tracks[current].Cover = f[0]
					coverKey = ""
					save()
					invalidate()
				}
			}
		})
		yy += 34
	}
	button(rx+max(0, (rw-42)/2), yy, min(42, rw), 32, "@expand", false, toggleImmersive)
	drawTransport()
	drawChrome()
}
func drawTransport() {
	fill(0, H-86, W, 86, cfg.Panel)
	by := H - 63
	fill(0, H-86, W, 1, mixColor(cfg.Panel, cfg.FG, .13))
	button(18, by, 42, 40, "@transport-shuffle", (!spotifyMode && cfg.Shuffle) || (spotifyMode && spNow.Shuffle), func() {
		if spotifyMode {
			spAction("PUT", fmt.Sprintf("/me/player/shuffle?state=%t", !spNow.Shuffle), nil)
		} else {
			cfg.Shuffle = !cfg.Shuffle
			save()
			invalidate()
		}
	})
	button(66, by, 42, 40, "@transport-prev", false, func() {
		if spotifyMode {
			spAction("POST", "/me/player/previous", nil)
		} else {
			nextTrack(-1)
		}
	})
	label := "@transport-play"
	if (!spotifyMode && playing()) || (spotifyMode && spNow.IsPlaying) {
		label = "@transport-pause"
	}
	button(114, by, 54, 40, label, true, toggle)
	button(174, by, 42, 40, "@transport-next", false, func() {
		if spotifyMode {
			spAction("POST", "/me/player/next", nil)
		} else {
			nextTrack(1)
		}
	})
	button(222, by, 42, 40, "@transport-repeat", (!spotifyMode && cfg.Repeat) || (spotifyMode && spNow.Repeat != "off" && spNow.Repeat != ""), func() {
		if spotifyMode {
			state := "context"
			if spNow.Repeat == "context" {
				state = "track"
			} else if spNow.Repeat == "track" {
				state = "off"
			}
			spAction("PUT", "/me/player/repeat?state="+state, nil)
		} else {
			cfg.Repeat = !cfg.Repeat
			save()
			invalidate()
		}
	})
	p, d := num(prop(controls, "currentPosition")), duration()
	if spotifyMode {
		p = float64(spNow.Progress) / 1000
		d = float64(spNow.Item.Duration) / 1000
	}
	sx := 325
	sw := max(30, W-455)
	text(270, by, 43, 40, fmtTime(p), cfg.FG, 12, false, true)
	drawSeekTrack(sx, by+20, sw, p, d)
	region(sx, by, sw, 40, func() {
		if d > 0 {
			v := float64(clickX-sx) / float64(sw) * d
			if spotifyMode {
				spAction("PUT", fmt.Sprintf("/me/player/seek?position_ms=%d", int(v*1000)), nil)
			} else {
				put(controls, "currentPosition", vd(v))
			}
		}
	})
	text(sx+sw+3, by, 43, 40, fmtTime(d), cfg.FG, 12, false, true)
	drawVolume(by)
}
func drawSettings(x, w int) {
	labels := []string{"Temas", "Espectro", "Estilo", "Sonidos", "EQ", "Cuenta", "Info"}
	for i, l := range labels {
		i := i
		button(x+i*w/len(labels), 130, w/len(labels)-3, 32, l, settingsTab == i, func() {
			settingsTab = i
			scroll = 0
			setKeyMode(false)
			setEdit("")
			if i == 5 && sourceSpotify && !profileTried {
				fetchProfile()
			}
		})
	}
	y := 178
	if settingsTab == 6 {
		text(x, y, w, 30, "INFORMACIÓN DE LA APLICACIÓN", cfg.Accent, 13, true, false)
		text(x, y+38, w, 42, "LÚMEN", cfg.FG, 32, true, false)
		text(x, y+85, w, 28, "Versión 1.0 · Windows x64", cfg.FG, cfg.Size, true, false)
		text(x, y+120, w, 28, "Reproductor nativo · Go / Win32", cfg.FG, cfg.Size, false, false)
		text(x, y+155, w, 28, "Motor de Spotify: Soloist (externo)", cfg.FG, cfg.Size, false, false)
		text(x, y+190, w, 28, "Sin navegador integrado · Portable", cfg.FG, cfg.Size, false, false)
		button(x, y+230, w, 32, "Instrucciones de inicio", false, showHelp)
		return
	}
	if settingsTab == 5 {
		drawAccount(x, y, w)
		return
	}
	if settingsTab == 3 {
		drawSoundSettings(x, y, w)
		return
	}
	if settingsTab == 4 {
		drawEQ(x, y, w)
		return
	}
	if settingsTab == 0 {
		text(x, y, w, 25, "ELIGE UNA COMBINACIÓN", cfg.Accent, 12, true, false)
		y += 32
		themes := []struct{ n, b, p, a, f string }{
			{"Nebula", "#101018", "#201a30", "#ad92ff", "#f5f2ff"},
			{"Cyber", "#10151c", "#202e3a", "#36dce0", "#e9faff"},
			{"Crimson", "#180e12", "#301a20", "#ed647a", "#ffe0e0"},
			{"Emerald", "#0d1715", "#192d26", "#56d6a0", "#d8f5e8"},
			{"Mono", "#101010", "#292929", "#b8b8b8", "#eeeeee"},
			{"Midnight", "#0b1120", "#182641", "#6595ff", "#d9e6ff"},
			{"TRON Red", "#090809", "#210d10", "#ff2525", "#fff1f0"},
			{"Solar", "#17110a", "#302314", "#ffb02e", "#fff1d9"},
			{"Glacier", "#101c24", "#203441", "#86e3ff", "#e9f7ff"},
			{"Ultraviolet", "#10091d", "#26163f", "#be71ff", "#f3e8ff"},
			{"Titanium", "#14191c", "#2a343a", "#b8d0d8", "#f0f5f5"},
			{"Obsidian", "#050505", "#171717", "#ffffff", "#f0f0f0"},
			{"Deep Ocean", "#060d14", "#101e2a", "#438aaf", "#d8eaf5"},
			{"Eclipse", "#100b16", "#201626", "#a477b6", "#efdfef"},
		}
		cols := 3
		if w < 430 {
			cols = 2
		}
		tw := (w - (cols-1)*8) / cols
		tile := max(43, min(66, (H-160-y)/((len(themes)+cols-1)/cols)))
		for i, t := range themes {
			t := t
			xx := x + (i%cols)*(tw+8)
			yy := y + (i/cols)*tile
			fill(xx, yy, tw, tile-5, t.p)
			text(xx+6, yy+1, tw-12, 23, t.n, t.f, 15, true, false)
			for j, c := range []string{t.b, t.p, t.a, t.f} {
				fill(xx+6+j*(tw-12)/4, yy+25, max(1, (tw-12)/4-2), max(7, tile-35), c)
			}
			if cfg.Bg == t.b && cfg.Accent == t.a {
				fill(xx, yy, 3, tile-5, t.a)
			}
			region(xx, yy, tw, tile-5, func() { cfg.Bg, cfg.Panel, cfg.Accent, cfg.FG = t.b, t.p, t.a, t.f; save() })
		}
		button(x, y+((len(themes)+cols-1)/cols)*tile+4, w, 30, "Personalizar colores manualmente", false, func() { settingsTab = 2 })
		return
	}
	if settingsTab == 1 {
		text(x, y, w, 25, "ESTILO DEL VISUALIZADOR · AJUSTES INDEPENDIENTES", cfg.Accent, 12, true, false)
		y += 30
		// Three columns keep the complete settings visible at the minimum window height.
		for i, v := range vizStyles {
			v := v
			button(x+(i%3)*w/3, y+(i/3)*30, w/3-4, 27, v, cfg.Viz == v, func() { switchViz(v) })
		}
		y += 94
		if cfg.Viz == "Desactivado" {
			text(x, y, w, 30, "Visualizador desactivado.", cfg.FG, cfg.Size, false, false)
			return
		}
		color := cfg.VizColor
		if color == "" {
			color = cfg.Accent
		}
		text(x, y, w/2, 28, "Color del visualizador", cfg.FG, cfg.Size, false, false)
		fill(x+w/2, y, 45, 25, color)
		region(x+w/2, y, 45, 25, func() {
			original := cfg.VizColor
			if original == "" {
				cfg.VizColor = cfg.Accent
			}
			colorPick(&cfg.VizColor)
			if original == "" && cfg.VizColor == cfg.Accent {
				cfg.VizColor = ""
				save()
			}
		})
		button(x+w/2+50, y, w/2-50, 25, "Tema", false, func() { cfg.VizColor = ""; save() })
		y += 31
		for _, v := range []struct {
			n            string
			p            *int
			lo, hi, step int
		}{
			{"Altura", &cfg.VizHeight, 25, 90, 5}, {"Sensibilidad", &cfg.VizGain, 50, 400, 25}, {"Suavidad", &cfg.VizSmooth, 0, 90, 5}, {"Umbral (-dB)", &cfg.VizThreshold, 35, 80, 5}, {"Separación", &cfg.VizGap, 1, 8, 1}, {"Grosor", &cfg.VizStroke, 1, 4, 1},
		} {
			v := v
			if v.p == &cfg.VizGap && cfg.Viz != "Barras" && cfg.Viz != "Simétrico" && cfg.Viz != "Circular radial" {
				continue
			}
			text(x, y, w/2, 25, fmt.Sprintf("%s: %d", v.n, *v.p), cfg.FG, cfg.Size, false, false)
			button(x+w/2, y, 48, 25, "−", false, func() { *v.p = max(v.lo, *v.p-v.step); save() })
			button(x+w/2+54, y, 48, 25, "+", false, func() { *v.p = min(v.hi, *v.p+v.step); save() })
			y += 27
		}
		if isCircular(cfg.Viz) {
			button(x, y, w, 26, "Rotación lenta", cfg.VizRotate, func() { cfg.VizRotate = !cfg.VizRotate; vizAngle = 0; save() })
			y += 30
		}
		button(x, y, w, 28, "Restablecer este visualizador", false, resetViz)
		return
	}
	for _, v := range []struct {
		n string
		p *string
	}{{"Fondo", &cfg.Bg}, {"Paneles", &cfg.Panel}, {"Acento", &cfg.Accent}, {"Texto", &cfg.FG}} {
		v := v
		text(x, y, w-75, 27, v.n, cfg.FG, cfg.Size, false, false)
		fill(x+w-70, y, 65, 24, *v.p)
		region(x+w-70, y, 65, 24, func() { colorPick(v.p) })
		y += 30
	}
	for _, v := range []struct {
		n    string
		p    *string
		opts []string
	}{{"Fuente", &cfg.Font, []string{"Segoe UI", "Segoe UI Variable Text", "Arial", "Georgia", "Verdana", "Consolas"}}} {
		v := v
		text(x, y, w/2, 28, v.n, cfg.FG, cfg.Size, false, false)
		button(x+w/2, y, w/2, 28, *v.p, false, func() {
			i := 0
			for j, s := range v.opts {
				if s == *v.p {
					i = j
				}
			}
			*v.p = v.opts[(i+1)%len(v.opts)]
			save()
		})
		y += 32
	}
	text(x, y, w/2, 28, fmt.Sprintf("Tamaño: %d", cfg.Size), cfg.FG, cfg.Size, false, false)
	button(x+w/2, y, 48, 28, "−", false, func() { cfg.Size = max(12, cfg.Size-1); save() })
	button(x+w/2+54, y, 48, 28, "+", false, func() { cfg.Size = min(22, cfg.Size+1); save() })
	if w/2 > 180 {
		button(x+w/2+108, y, w/2-108, 28, "Original", false, func() { cfg.Size = 18; cfg.Font = "Segoe UI"; save() })
	}
	y += 34
	button(x, y, w, 28, "Siempre visible", cfg.AlwaysOnTop, func() { cfg.AlwaysOnTop = !cfg.AlwaysOnTop; applyTop(); save() })
	y += 34
	button(x, y, w, 28, "Restablecer estilo", false, func() {
		cfg.Bg = "#101018"
		cfg.Panel = "#1b1b28"
		cfg.Accent = "#ad92ff"
		cfg.FG = "#f5f2ff"
		cfg.Font = "Segoe UI"
		cfg.Size = 18
		cfg.VizProfiles[cfg.Viz] = activeViz()
		cfg.Viz = "Barras"
		applyViz(defaultViz("Barras"))
		vizAngle = 0
		cfg.TouchVolume = 35
		cfg.Sound = "Silencio"
		save()
	})
}

type SPTrack struct {
	URI, Name string
	Duration  int `json:"duration_ms"`
	Artists   []struct{ Name string }
	Album     struct{ Images []struct{ URL string } }
}

func (t SPTrack) artist() string {
	var l []string
	for _, a := range t.Artists {
		l = append(l, a.Name)
	}
	return strings.Join(l, ", ")
}

type SPPlaylist struct{ Name, URI, ID string }
type SPState struct {
	Shuffle   bool   `json:"shuffle_state"`
	Repeat    string `json:"repeat_state"`
	IsPlaying bool   `json:"is_playing"`
	Progress  int    `json:"progress_ms"`
	Item      SPTrack
	Device    struct {
		ID, Name string
		Volume   *int `json:"volume_percent"`
	}
}
type SPDevice struct {
	ID, Name string
	Active   bool `json:"is_active"`
}

var spNow SPState
var spResults []SPTrack
var spLists []SPPlaylist
var spListMode = true
var spQueueView, spQueueBusy, spQueueAdding bool
var spQueueGeneration int
var spQueueErr string
var spQueueCurrent SPTrack
var spQueueItems []SPTrack
var spQueuePending []SPTrack
var detailURI, detailName string
var detailTracks []playlistRow
var detailLoading bool
var detailGeneration int
var spListsBusy bool
var spSelected string
var spDevicesBusy bool
var spDevices []SPDevice
var spCover image.Image
var spCoverURL string
var spAccess, spRefresh string
var spExpiry time.Time
var spBusy, spPoll bool
var engine *exec.Cmd
var keyMode bool

const soloName = "Lumen Soloist"
const soloDownload = "https://developer.spotify.com/documentation/soloist/reference/downloads-and-updates"
const soloKeyURL = "https://developer.spotify.com/dashboard/soloist"

var spHTTP = &http.Client{Timeout: 15 * time.Second}
var messages = make(chan func(), 64)
var closing = make(chan struct{})

func post(fn func()) {
	select {
	case <-closing:
		return
	case messages <- fn:
		call(u, "PostMessageW", hwnd, 0x8001, 0, 0)
	}
}
func browser(s string) { call(shell, "ShellExecuteW", 0, str("open"), str(s), 0, 0, 1) }
func tokenRequest(v url.Values) (string, string, time.Time, error) {
	r, e := spHTTP.PostForm("https://accounts.spotify.com/api/token", v)
	if e != nil {
		return "", "", time.Time{}, e
	}
	defer r.Body.Close()
	var t struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Expires int    `json:"expires_in"`
		Error   string `json:"error"`
	}
	json.NewDecoder(r.Body).Decode(&t)
	if r.StatusCode != 200 || t.Access == "" {
		return "", "", time.Time{}, fmt.Errorf("Spotify: %d %s", r.StatusCode, t.Error)
	}
	return t.Access, t.Refresh, time.Now().Add(time.Duration(t.Expires) * time.Second), nil
}

const redirect = "http://127.0.0.1:43891/callback"

func randString() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
func connect() {
	id := editText()
	if id == "" {
		id = cfg.Client
	}
	if len(id) != 32 && len(cfg.Client) == 32 {
		id = cfg.Client
	}
	if len(id) != 32 {
		setStatus("Pega tu Client ID de Spotify (32 caracteres) arriba.")
		return
	}
	if spBusy {
		return
	}
	cfg.Client = id
	save()
	spBusy = true
	setStatus("Autoriza Lúmen en tu navegador; puedes cerrarlo después.")
	go func() {
		defer func() { post(func() { spBusy = false }) }()
		ln, e := net.Listen("tcp", "127.0.0.1:43891")
		if e != nil {
			post(func() { setStatus("No se pudo abrir el puerto de autorización.") })
			return
		}
		ver, state := randString(), randString()
		h := sha256.Sum256([]byte(ver))
		ch := make(chan string, 1)
		mux := http.NewServeMux()
		mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("state") != state {
				http.Error(w, "Estado inválido", 400)
				return
			}
			code := r.URL.Query().Get("code")
			if code == "" {
				http.Error(w, "Autorización denegada", 400)
				return
			}
			fmt.Fprint(w, "Lúmen autorizado. Puedes cerrar esta pestaña.")
			select {
			case ch <- code:
			default:
			}
		})
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
		go srv.Serve(ln)
		defer srv.Shutdown(context.Background())
		v := url.Values{"client_id": {id}, "response_type": {"code"}, "redirect_uri": {redirect}, "state": {state}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(h[:])}, "scope": {"user-read-playback-state user-modify-playback-state user-read-currently-playing playlist-read-private playlist-read-collaborative user-read-private"}}
		browser("https://accounts.spotify.com/authorize?" + v.Encode())
		select {
		case code := <-ch:
			access, refresh, expiry, e := tokenRequest(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect}, "client_id": {id}, "code_verifier": {ver}})
			post(func() {
				if e != nil {
					setStatus(e.Error())
					return
				}
				spAccess, spRefresh, spExpiry = access, refresh, expiry
				if refresh != "" {
					writeSecret("spotify-refresh.dpapi", refresh)
				}
				if !keyMode {
					setEdit("")
				}
				setStatus("Spotify conectado. Busca música o elige un dispositivo.")
				fetchState()
				fetchDevices()
				fetchPlaylists()
				profileTried = false
				fetchProfile()
			})
		case <-time.After(3 * time.Minute):
			post(func() { setStatus("Tiempo de autorización agotado.") })
		}
	}()
}
func spReq(token, method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r, e := http.NewRequest(method, "https://api.spotify.com/v1"+path, rd)
	if e != nil {
		return nil, e
	}
	r.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	resp, e := spHTTP.Do(r)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Spotify HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return b, e
}
func shortErr(e error) string {
	if e == nil {
		return ""
	}
	s := e.Error()
	if len(s) > 170 {
		s = s[:170]
	}
	return s
}
func spAction(method, path string, body any) {
	if spAccess == "" {
		setStatus("Conecta primero tu cuenta Spotify.")
		return
	}
	if spSelected != "" && strings.HasPrefix(path, "/me/player/") && !strings.Contains(path, "device_id=") {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		path += sep + "device_id=" + url.QueryEscape(spSelected)
	}
	token := spAccess
	go func() {
		_, e := spReq(token, method, path, body)
		post(func() {
			if e != nil {
				if strings.Contains(e.Error(), "HTTP 404") {
					setStatus("Sin receptor activo. Inicia Motor local y actualiza equipos.")
					fetchDevices()
				} else {
					setStatus(shortErr(e))
				}
				return
			}
			setStatus("Comando enviado a Spotify.")
			fetchState()
		})
	}()
}
func fetchDevices() {
	if spAccess == "" || spDevicesBusy {
		return
	}
	spDevicesBusy = true
	token := spAccess
	go func() {
		b, e := spReq(token, "GET", "/me/player/devices", nil)
		var r struct{ Devices []SPDevice }
		json.Unmarshal(b, &r)
		post(func() {
			spDevicesBusy = false
			if e != nil {
				setStatus(shortErr(e))
				return
			}
			spDevices = r.Devices
			found := false
			for _, d := range spDevices {
				if d.ID == spSelected {
					found = true
				}
				if strings.EqualFold(d.Name, soloName) && engine != nil {
					spSelected = d.ID
					found = true
				}
			}
			if !found {
				spSelected = ""
			}
			invalidate()
		})
	}()
}
func fetchState() {
	if spAccess == "" || spPoll {
		return
	}
	if time.Now().After(spExpiry.Add(-30 * time.Second)) {
		if spRefresh == "" || spBusy {
			return
		}
		spBusy = true
		id, refresh := cfg.Client, spRefresh
		go func() {
			ac, re, ex, e := tokenRequest(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {id}})
			post(func() {
				spBusy = false
				if e != nil {
					spAccess = ""
					setStatus("Sesión caducada: vuelve a conectar Spotify.")
					return
				}
				spAccess, spExpiry = ac, ex
				if re != "" {
					spRefresh = re
					writeSecret("spotify-refresh.dpapi", re)
				}
				fetchState()
			})
		}()
		return
	}
	spPoll = true
	token := spAccess
	go func() {
		b, e := spReq(token, "GET", "/me/player", nil)
		var st SPState
		json.Unmarshal(b, &st)
		post(func() {
			spPoll = false
			if e != nil {
				return
			}
			spNow = st
			if st.Device.Volume != nil && !spVolumeSending && !spVolumeDirty && time.Since(spVolumeChanged) > 2*time.Second && (spSelected == "" || st.Device.ID == spSelected) {
				cfg.SPVolume = max(0, min(100, *st.Device.Volume))
				if cfg.SPVolume > 0 {
					cfg.SPLastVolume = cfg.SPVolume
				}
			}
			if current < 0 && engine != nil && st.Device.Name == soloName && st.IsPlaying {
				spotifyMode = true
			}
			u := ""
			if len(st.Item.Album.Images) > 0 {
				u = st.Item.Album.Images[0].URL
			}
			if u != spCoverURL {
				spCoverURL = u
				spCover = nil
				if u != "" {
					go func() {
						r, e := spHTTP.Get(u)
						if e != nil {
							return
						}
						defer r.Body.Close()
						b, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
						im := decodeImage(b)
						post(func() {
							if spCoverURL == u {
								spCover = im
								invalidate()
							}
						})
					}()
				}
			}
			invalidate()
		})
	}()
}
func fetchPlaylists() {
	spQueueView = false
	searchGeneration++
	spListMode = true
	detailURI = ""
	detailGeneration++
	scroll = 0
	invalidate()
	if spAccess == "" {
		setStatus("Conecta Spotify para cargar tus playlists.")
		return
	}
	if spListsBusy {
		return
	}
	spListsBusy = true
	token := spAccess
	go func() {
		var lists []SPPlaylist
		var err error
		for offset := 0; offset <= 100000; offset += 50 {
			var page struct {
				Items []SPPlaylist
				Next  string
			}
			var b []byte
			b, err = spReq(token, "GET", fmt.Sprintf("/me/playlists?limit=50&offset=%d", offset), nil)
			if err != nil {
				break
			}
			err = json.Unmarshal(b, &page)
			if err != nil {
				break
			}
			for _, p := range page.Items {
				if p.URI != "" {
					lists = append(lists, p)
				}
			}
			if page.Next == "" || len(page.Items) == 0 {
				break
			}
		}
		post(func() {
			spListsBusy = false
			if token != spAccess {
				return
			}
			if err != nil {
				setStatus(shortErr(err))
				return
			}
			spLists = lists
			setStatus(fmt.Sprintf("%d playlists cargadas. Clic para reproducir.", len(lists)))
			invalidate()
		})
	}()
}
func playlistURI(v string) string {
	v = strings.TrimSpace(v)
	id := ""
	if strings.HasPrefix(v, "spotify:playlist:") {
		id = strings.TrimPrefix(v, "spotify:playlist:")
	} else if u, e := url.Parse(v); e == nil && u.Scheme == "https" && u.Host == "open.spotify.com" {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		for i := 0; i+1 < len(parts); i++ {
			if parts[i] == "playlist" {
				id = parts[i+1]
				break
			}
		}
	}
	if len(id) != 22 {
		return ""
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return ""
		}
	}
	return "spotify:playlist:" + id
}
func playSP(body any) {
	if spAccess == "" {
		setStatus("Conecta Spotify primero.")
		return
	}
	if engine != nil && spSelected == "" {
		setStatus("Vincula Lumen Soloist desde Spotify Connect y actualiza equipos.")
		fetchDevices()
		return
	}
	if len(spDevices) == 0 {
		setStatus("Sin receptor. Inicia el motor o abre un receptor Spotify Connect.")
		fetchDevices()
		return
	}
	path := "/me/player/play"
	if spSelected != "" {
		path += "?device_id=" + url.QueryEscape(spSelected)
	}
	cancelEQ()
	method(controls, "pause")
	spotifyMode = true
	spAction("PUT", path, body)
}
func playPlaylistLink() {
	uri := playlistURI(editText())
	if uri == "" {
		setStatus("Pega un enlace de playlist de Spotify en el campo superior.")
		return
	}
	playSP(map[string]any{"context_uri": uri})
}
func searchSP() {
	q := editText()
	if playlistURI(q) != "" {
		playPlaylistLink()
		return
	}
	spListMode = false
	detailURI = ""
	detailGeneration++
	searchGeneration++
	gen := searchGeneration
	if q == "" || spAccess == "" {
		setStatus("Conecta Spotify y escribe una canción o artista.")
		return
	}
	token := spAccess
	go func() {
		b, e := spReq(token, "GET", "/search?type=track&limit=10&q="+url.QueryEscape(q), nil)
		var r struct{ Tracks struct{ Items []SPTrack } }
		json.Unmarshal(b, &r)
		post(func() {
			if gen != searchGeneration || token != spAccess {
				return
			}
			if e != nil {
				setStatus(shortErr(e))
				return
			}
			spResults = r.Tracks.Items
			spListMode = false
			scroll = 0
			setStatus(fmt.Sprintf("%d resultados de Spotify", len(spResults)))
			invalidate()
		})
	}()
}

// DPAPI protects private credentials at rest for the current Windows user.
type dataBlob struct {
	Size uint32
	Data *byte
}

func protectSecret(data []byte, decrypt bool) ([]byte, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("Dato vacío")
	}
	in := dataBlob{uint32(len(data)), &data[0]}
	var out dataBlob
	name := "CryptProtectData"
	if decrypt {
		name = "CryptUnprotectData"
	}
	r := call(crypt, name, uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 1, uintptr(unsafe.Pointer(&out)))
	runtime.KeepAlive(data)
	if r == 0 || out.Data == nil {
		return nil, fmt.Errorf("No se pudo acceder al secreto protegido por Windows")
	}
	defer call(k, "LocalFree", uintptr(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, int(out.Size))...), nil
}
func writeSecret(name, value string) error {
	b, e := protectSecret([]byte(value), false)
	if e != nil {
		return e
	}
	return os.WriteFile(filepath.Join(dataDir, name), b, 0600)
}
func readSecret(name string) string {
	b, e := os.ReadFile(filepath.Join(dataDir, name))
	if e != nil {
		return ""
	}
	b, e = protectSecret(b, true)
	if e != nil {
		return ""
	}
	return string(b)
}
func setKeyMode(on bool) {
	if keyMode == on {
		return
	}
	keyMode = on
	setEdit("")
	var mask uintptr
	if on {
		mask = 0x2022
	}
	call(u, "SendMessageW", edit, 0xCC, mask, 0)
	call(u, "InvalidateRect", edit, 0, 1)
	hint := "Buscar / pegar enlace / Client ID"
	if on {
		hint = "Clave privada de Spotify Soloist"
	}
	call(u, "SendMessageW", edit, 0x1501, 1, str(hint))
	invalidate()
}
func soloPath() string {
	exe, _ := os.Executable()
	return filepath.Join(filepath.Dir(exe), "soloist.exe")
}
func configureEngine() {
	setKeyMode(true)
	setStatus("Pega tu clave Soloist. No es el Client ID.")
	call(u, "SetFocus", edit)
}
func saveEngineKey() {
	key := editText()
	if len(key) < 8 || strings.ContainsAny(key, " \r\n\t") {
		setStatus("Pega la clave Soloist completa, sin espacios.")
		return
	}
	if e := writeSecret("soloist-key.dpapi", key); e != nil {
		setStatus(e.Error())
		return
	}
	setKeyMode(false)
	if engine != nil {
		engine.Process.Kill()
		setStatus("Clave guardada. Cuando el motor se detenga, pulsa Motor local.")
		return
	}
	startEngine()
}
func startEngine() {
	if engine != nil {
		fetchDevices()
		setStatus("Motor en ejecución. Si no aparece, vincúlalo desde Spotify Connect.")
		return
	}
	p := soloPath()
	if _, e := os.Stat(p); e != nil {
		setStatus("Falta soloist.exe. Descarga Soloist oficial y extráelo junto a Lumen.exe.")
		return
	}
	key := readSecret("soloist-key.dpapi")
	if key == "" {
		configureEngine()
		return
	}
	base := filepath.Join(dataDir, "soloist")
	if e := os.MkdirAll(base, 0700); e != nil {
		setStatus(e.Error())
		return
	}
	// Do not persist the engine's potentially sensitive output.
	c := exec.Command(p, "--device-name", soloName, "--api-key", key, "--data-dir", filepath.Join(base, "data"), "--cache-dir", filepath.Join(base, "cache"), "--cache-size", "256")
	c.Dir = filepath.Dir(p)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 | 0x00000004}
	job, je := createEngineJob()
	if je != nil {
		setStatus("No se pudo proteger el motor: " + je.Error())
		return
	}
	if e := c.Start(); e != nil {
		call(k, "CloseHandle", job)
		setStatus("No se pudo iniciar Soloist. Comprueba que sea la versión Windows x64.")
		return
	}
	if e := attachAndResume(job, uint32(c.Process.Pid)); e != nil {
		c.Process.Kill()
		c.Wait()
		call(k, "CloseHandle", job)
		setStatus("No se pudo vincular Soloist al cierre: " + e.Error())
		return
	}
	engineJob = job
	engine = c
	spSelected = ""
	setStatus("Soloist iniciado. Si es la primera vez, vincula Lumen Soloist desde Spotify.")
	fetchDevices()
	go func() {
		e := c.Wait()
		post(func() {
			if engine != c {
				return
			}
			engine = nil
			if engineJob != 0 {
				call(k, "CloseHandle", engineJob)
				engineJob = 0
			}
			spSelected = ""
			if c.ProcessState.ExitCode() == 10 {
				setStatus("Soloist caducó. Descarga una versión nueva desde Spotify.")
			} else if e != nil {
				setStatus("Soloist se detuvo. Comprueba clave, versión y conexión.")
			} else {
				setStatus("Motor Spotify detenido.")
			}
			fetchDevices()
		})
	}()
}
func restoreSpotify() {
	if cfg.Client == "" || spBusy {
		return
	}
	refresh := readSecret("spotify-refresh.dpapi")
	if refresh == "" {
		return
	}
	spBusy = true
	id := cfg.Client
	go func() {
		ac, re, ex, e := tokenRequest(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {id}})
		post(func() {
			spBusy = false
			if e != nil {
				setStatus("No se restauró Spotify. Pulsa Conectar.")
				return
			}
			spAccess, spRefresh, spExpiry = ac, refresh, ex
			if re != "" {
				spRefresh = re
				writeSecret("spotify-refresh.dpapi", re)
			}
			setStatus("Spotify conectado automáticamente.")
			fetchDevices()
			fetchState()
			fetchPlaylists()
			profileTried = false
			fetchProfile()
		})
	}()
}
func signOutSpotify() {
	spQueueGeneration++
	spQueueView, spQueueBusy, spQueueAdding = false, false, false
	spQueueItems, spQueuePending = nil, nil
	spQueueCurrent = SPTrack{}
	spQueueErr = ""
	profileGeneration++
	profileBusy = false
	profileTried = false
	profileName = ""
	profileImage = nil
	avatarCache = nil
	avatarPixels = nil
	avatarSize = 0
	searchGeneration++
	spAccess = ""
	spVolumeDirty = false
	spRefresh = ""
	os.Remove(filepath.Join(dataDir, "spotify-refresh.dpapi"))
	if engine != nil {
		engine.Process.Kill()
	}
	spNow = SPState{}
	spCover = nil
	spResults = nil
	spDevices = nil
	spLists = nil
	detailURI = ""
	detailGeneration++
	spSelected = ""
	spotifyMode = false
	setStatus("Sesión Spotify cerrada en Lúmen.")
}
func fetchProfile() {
	if spAccess == "" || profileBusy {
		return
	}
	profileBusy = true
	profileTried = true
	profileGeneration++
	gen := profileGeneration
	token := spAccess
	go func() {
		b, e := spReq(token, "GET", "/me", nil)
		var r struct {
			DisplayName string `json:"display_name"`
			Images      []struct{ URL string }
		}
		if e == nil {
			e = json.Unmarshal(b, &r)
		}
		var im image.Image
		if e == nil && len(r.Images) > 0 && r.Images[0].URL != "" {
			res, err := spHTTP.Get(r.Images[0].URL)
			if err == nil {
				data, _ := io.ReadAll(io.LimitReader(res.Body, 2<<20))
				res.Body.Close()
				im = decodeImage(data)
				if im != nil {
					b := im.Bounds()
					small := image.NewRGBA(image.Rect(0, 0, 64, 64))
					for yy := 0; yy < 64; yy++ {
						for xx := 0; xx < 64; xx++ {
							small.Set(xx, yy, im.At(b.Min.X+xx*b.Dx()/64, b.Min.Y+yy*b.Dy()/64))
						}
					}
					im = small
				}
			}
		}
		post(func() {
			if gen != profileGeneration {
				return
			}
			profileBusy = false
			if e != nil {
				return
			}
			profileName = r.DisplayName
			profileImage = im
			invalidate()
		})
	}()
}
func drawProfile(x, y, w int) {
	if profileImage != nil { // keep cover pixel cache independent from the small avatar
		oldCover, oldSize, oldPixels := cachedCover, cachedSize, cachedPixels
		cachedCover, cachedSize, cachedPixels = avatarCache, avatarSize, avatarPixels
		drawCover(x, y, 48, profileImage)
		avatarCache, avatarSize, avatarPixels = cachedCover, cachedSize, cachedPixels
		cachedCover, cachedSize, cachedPixels = oldCover, oldSize, oldPixels
	} else {
		fill(x, y, 48, 48, cfg.Panel)
		text(x, y, 48, 48, "♫", cfg.Accent, 24, true, true)
	}
	n := profileName
	if n == "" {
		n = "Cuenta de Spotify"
		if spAccess == "" {
			n = "Spotify no conectado"
		}
	}
	text(x+60, y, w-60, 27, n, cfg.FG, cfg.Size+2, true, false)
	msg := "Conectado"
	if spAccess == "" {
		msg = "Autoriza tu cuenta para empezar"
	} else if profileBusy {
		msg = "Cargando perfil…"
	} else if profileName == "" {
		msg = "Si no aparece tu perfil, vuelve a autorizar"
	}
	text(x+60, y+27, w-60, 21, msg, cfg.Accent, 13, false, false)
}

var avatarCache image.Image
var avatarSize int
var avatarPixels []byte

func drawAccount(x, y, w int) {
	if keyMode {
		button(x, y, w, 32, "Guardar clave e iniciar", true, saveEngineKey)
		button(x, y+39, w, 30, "Obtener clave Soloist", false, func() { browser(soloKeyURL) })
		button(x, y+76, w, 30, "Descargar Soloist oficial", false, func() { browser(soloDownload) })
		button(x, y+113, w, 30, "Cancelar", false, func() { setKeyMode(false) })
		return
	}
	if !sourceSpotify {
		text(x, y, w, 27, "REPRODUCCIÓN LOCAL", cfg.Accent, 14, true, false)
		text(x, y+32, w, 30, "Los temas y el ecualizador están en las otras pestañas.", cfg.FG, 14, false, false)
		button(x, y+70, w, 34, "Configurar Spotify", false, func() {
			sourceSpotify = true
			cfg.Source = "spotify"
			save()
			sideScroll = 0
			fetchProfile()
			invalidate()
		})
		return
	}
	drawProfile(x, y, w)
	y += 60
	half := (w - 5) / 2
	button(x, y, half, 32, "Conectar", spAccess != "", connect)
	button(x+half+5, y, w-half-5, 32, "Cerrar sesión", false, signOutSpotify)
	y += 37
	button(x, y, half, 30, "Motor local", engine != nil, startEngine)
	button(x+half+5, y, w-half-5, 30, "Actualizar equipos", false, fetchDevices)
	y += 35
	button(x, y, half, 30, "Clave Soloist", false, configureEngine)
	button(x+half+5, y, w-half-5, 30, "Descargar motor", false, func() { browser(soloDownload) })
	y += 35
	button(x, y, half, 30, "Actualizar perfil", false, fetchProfile)
	button(x+half+5, y, w-half-5, 30, "Dashboard", false, func() { browser("https://developer.spotify.com/dashboard") })
	y += 37
	text(x, y, w, 25, "DISPOSITIVOS DE REPRODUCCIÓN", cfg.Accent, 13, true, false)
	y += 29
	if len(spDevices) == 0 {
		text(x, y, w, 28, "Sin equipos. Inicia el motor y actualiza.", cfg.FG, 14, false, false)
	}
	rows := max(0, (H-120-y)/31)
	scroll = min(scroll, max(0, len(spDevices)-rows))
	for i := scroll; i < len(spDevices) && i < scroll+rows; i++ {
		d := spDevices[i]
		button(x, y+(i-scroll)*31, w, 28, d.Name, d.Active || d.ID == spSelected, func() {
			spSelected = d.ID
			method(controls, "pause")
			spotifyMode = true
			spAction("PUT", "/me/player", map[string]any{"device_ids": []string{d.ID}, "play": false})
		})
	}
}
func drawSpotify(x, w int) {
	if spAccess == "" {
		text(x, 140, w, 38, "Conecta tu cuenta para escuchar Spotify.", cfg.FG, cfg.Size, true, false)
		button(x, 185, w, 34, "Abrir configuración de Spotify", true, showAccount)
		return
	}
	if spQueueView {
		drawSPQueue(x, w)
		return
	}
	if detailURI != "" {
		drawPlaylistDetail(x, w)
		return
	}
	b := (w - 10) / 3
	button(x, 134, b, 34, "Buscar", true, searchSP)
	button(x+b+5, 134, b, 34, "Abrir enlace", false, func() {
		uri := playlistURI(editText())
		if uri == "" {
			setStatus("Pega un enlace de playlist.")
			return
		}
		openPlaylist(uri, "Playlist de Spotify")
	})
	button(x+2*(b+5), 134, w-2*(b+5), 34, "Reproducir enlace", false, playPlaylistLink)
	y := 180
	if spListMode {
		text(x, y, w, 27, "TUS PLAYLISTS", cfg.Accent, 13, true, false)
		y += 30
		rows := max(0, (H-125-y)/40)
		scroll = min(scroll, max(0, len(spLists)-rows))
		for i := scroll; i < len(spLists) && i < scroll+rows; i++ {
			p := spLists[i]
			yy := y + (i-scroll)*40
			fill(x, yy, w, 36, cfg.Panel)
			text(x+8, yy, w-60, 36, p.Name, cfg.FG, cfg.Size, true, false)
			region(x, yy, w-48, 36, func() { openPlaylist(p.URI, p.Name) })
			button(x+w-44, yy+2, 42, 32, "▶", true, func() { playSP(map[string]any{"context_uri": p.URI}) })
		}
		return
	}
	text(x, y, w, 28, "RESULTADOS DE BÚSQUEDA", cfg.Accent, 13, true, false)
	y += 32
	if len(spResults) == 0 {
		text(x, y, w, 34, "Escribe una canción o artista y pulsa Buscar.", cfg.FG, 14, false, false)
		return
	}
	rows := max(0, (H-125-y)/46)
	scroll = min(scroll, max(0, len(spResults)-rows))
	for i := scroll; i < len(spResults) && i < scroll+rows; i++ {
		t := spResults[i]
		yy := y + (i-scroll)*46
		fill(x, yy, w, 42, cfg.Panel)
		drawThumb(x+5, yy+4, t)
		text(x+46, yy, w-150, 23, t.Name, cfg.FG, cfg.Size, true, false)
		text(x+46, yy+23, w-150, 18, t.artist(), cfg.FG, 13, false, false)
		text(x+w-99, yy, 50, 42, fmtTime(float64(t.Duration)/1000), cfg.FG, 13, false, true)
		region(x, yy, w-48, 42, func() { playSP(map[string]any{"uris": []string{t.URI}}) })
		button(x+w-44, yy+4, 40, 34, "+", false, func() { addSPQueue(t) })
	}
}

type wndclass struct {
	Size, Style                                               uint32
	Proc                                                      uintptr
	ClsExtra, WndExtra                                        int32
	Instance, Icon, Cursor, Background, Menu, Name, SmallIcon uintptr
}
type msg struct {
	Hwnd    uintptr
	Message uint32
	W, L    uintptr
	Time    uint32
	X, Y    int32
	Private uint32
}
type paint struct {
	DC                 uintptr
	Erase              int32
	R                  Rect
	Restore, IncUpdate int32
	Reserved           [32]byte
}
type minmax struct{ Reserved, MaxSize, MaxPos, MinTrack, MaxTrack [2]int32 }

func wndproc(h uintptr, m uint32, w, l uintptr) uintptr {
	switch m {
	case 0x83: // custom non-client area
		return 0
	case 0x84:
		return hitWindow(h, l)
	case 0x100:
		if w == 0x1b && fullscreen {
			toggleFull()
			return 0
		}
		if w == 0x1b && immersive {
			toggleImmersive()
			return 0
		}
		if w == 0x7a {
			toggleFull()
			return 0
		}
	case 0x24:
		if l != 0 {
			p := (*minmax)(unsafe.Pointer(l))
			p.MinTrack = [2]int32{1000, 700}
			if !fullscreen {
				setMaxBounds(h, p)
			}
		}
		return 0
	case 5:
		invalidate()
		return 0
	case 0x14:
		return 1
	case 0x0f:
		var p paint
		target := call(u, "BeginPaint", h, uintptr(unsafe.Pointer(&p)))
		var r Rect
		call(u, "GetClientRect", h, uintptr(unsafe.Pointer(&r)))
		if !volumeOpen && vizRect.R > vizRect.L && p.R.L >= vizRect.L && p.R.T >= vizRect.T && p.R.R <= vizRect.R && p.R.B <= vizRect.B {
			drawVizBuffered(target)
			call(u, "EndPaint", h, uintptr(unsafe.Pointer(&p)))
			return 0
		}
		if r.R > 0 && r.B > 0 {
			dc = call(g, "CreateCompatibleDC", target)
			bmp := call(g, "CreateCompatibleBitmap", target, uintptr(r.R), uintptr(r.B))
			old := call(g, "SelectObject", dc, bmp)
			draw()
			call(g, "BitBlt", target, 0, 0, uintptr(r.R), uintptr(r.B), dc, 0, 0, 0x00CC0020)
			call(g, "SelectObject", dc, old)
			call(g, "DeleteObject", bmp)
			call(g, "DeleteDC", dc)
		}
		call(u, "EndPaint", h, uintptr(unsafe.Pointer(&p)))
		return 0
	case 0x200:
		mx, my := int(int16(l&65535)), int(int16(l>>16))
		updateVolumeHover(mx, my)
		updateDrag(mx, my)
		updateHover(mx, my)
		return 0
	case 0x201:
		clickX = int(int16(l & 65535))
		y := int(int16(l >> 16))
		if beginDrag(h, clickX, y) {
			return 0
		}
		updateHover(clickX, y)
		downHit = mouseHit
		pressed = downHit != (Rect{})
		if pressed {
			call(u, "SetCapture", h)
			invalidate()
		}
		return 0
	case 0x202:
		clickX = int(int16(l & 65535))
		y := int(int16(l >> 16))
		if dragKind != 0 {
			updateDrag(clickX, y)
			finishDrag()
			call(u, "ReleaseCapture")
			return 0
		}
		updateHover(clickX, y)
		r := downHit
		valid := pressed && r == mouseHit
		pressed = false
		downHit = Rect{}
		call(u, "ReleaseCapture")
		if valid {
			for i := len(hits) - 1; i >= 0; i-- {
				if hits[i].r == r {
					fn := hits[i].fn
					if !(view == "Personalizar" && settingsTab == 3) {
						playTouch(cfg.Sound)
					}
					fn()
					break
				}
			}
		}
		invalidate()
		return 0
	case 0x215: // capture changed
		if dragKind != 0 {
			finishDrag()
		}
		if pressed {
			pressed = false
			downHit = Rect{}
			invalidate()
		}
		return 0
	case 0x02e0: // DPI change
		if l != 0 {
			r := (*Rect)(unsafe.Pointer(l))
			call(u, "SetWindowPos", h, 0, uintptr(r.L), uintptr(r.T), uintptr(r.R-r.L), uintptr(r.B-r.T), 0x14)
		}
		invalidate()
		return 0
	case 0x20a:
		delta := int(int16(w >> 16))
		pt := point{int32(int16(l & 65535)), int32(int16(l >> 16))}
		call(u, "ScreenToClient", hwnd, uintptr(unsafe.Pointer(&pt)))
		if !immersive && pt.X >= 0 && pt.X < sidebarWidth {
			if delta < 0 {
				sideScroll += 3
			} else {
				sideScroll = max(0, sideScroll-3)
			}
			invalidate()
			return 0
		}
		if delta < 0 {
			scroll += 3
		} else {
			scroll = max(0, scroll-3)
		}
		invalidate()
		return 0
	case 0x133: // theme the native edit control
		if l == edit {
			if editBrush == 0 || editBrushColor != cfg.Panel {
				if editBrush != 0 {
					call(g, "DeleteObject", editBrush)
				}
				editBrush = call(g, "CreateSolidBrush", rgb(cfg.Panel))
				editBrushColor = cfg.Panel
			}
			call(g, "SetTextColor", w, rgb(cfg.FG))
			call(g, "SetBkColor", w, rgb(cfg.Panel))
			return editBrush
		}
	case 0x111:
		if w>>16 == 0x300 {
			scroll = 0
			invalidate()
		}
		return 0
	case 0x113:
		ticks++
		minimized := call(u, "IsIconic", hwnd) != 0
		if !minimized {
			updateChrome()
			var pt point
			call(u, "GetCursorPos", uintptr(unsafe.Pointer(&pt)))
			call(u, "ScreenToClient", hwnd, uintptr(unsafe.Pointer(&pt)))
			updateVolumeHover(int(pt.X), int(pt.Y))
			updateHover(int(pt.X), int(pt.Y))
		}
		tickVolume()
		tickEQ()
		active := (!spotifyMode && playing()) || (spotifyMode && spNow.IsPlaying)
		localOutput := !spotifyMode || (engine != nil && (spNow.Device.Name == soloName || spNow.Device.Name == ""))
		captureWanted := !minimized && active && localOutput && cfg.Viz != "Desactivado"
		updateCapture(captureWanted)
		if !minimized && cfg.Viz != "Desactivado" {
			vizLive := captureWanted
			if captureWanted && spotifyMode {
				if ticks%40 == 1 || (soloMeter == 0 && ticks%20 == 0) {
					refreshSoloMeter()
				}
				if soloMeter != 0 {
					var peakValue float32
					if !failed(com(soloMeter, 3, uintptr(unsafe.Pointer(&peakValue)))) && peakValue < 0.001 {
						vizLive = false
					}
				}
			}
			updateSpectrum(vizLive)
			if vizRect.R > vizRect.L && (active || ticks%4 == 0) {
				call(u, "InvalidateRect", hwnd, uintptr(unsafe.Pointer(&vizRect)), 0)
			}
		}

		if !spotifyMode {
			st := num(prop(player, "playState"))
			p := st == 3
			if (!eqPreparing || eqKeepPlaying) && current >= 0 && wasPlaying && st == 8 {
				if cfg.Repeat {
					playTrack(current)
				} else {
					nextTrack(1)
				}
			}
			if st == 3 || st == 2 || st == 1 || st == 8 {
				wasPlaying = p
			}
		}
		if ticks%80 == 0 && (spotifyMode || view == "Spotify" || engine != nil) {
			fetchState()
			if !minimized && !immersive && view == "Spotify" && spQueueView {
				fetchSPQueue()
			}
			if engine != nil {
				fetchDevices()
			}
		}
		if !minimized && ticks%20 == 0 {
			invalidate()
		}
		return 0
	case 0x8001:
		for {
			select {
			case f := <-messages:
				f()
			default:
				invalidate()
				return 0
			}
		}
	case 2:
		close(closing)
		if engineJob != 0 {
			call(k, "CloseHandle", engineJob)
			engineJob = 0
		}
		stopCapture()
		cancelEQ()
		call(winmm, "PlaySoundW", 0, 0, 0)
		if editFont != 0 {
			call(g, "DeleteObject", editFont)
		}
		if editBrush != 0 {
			call(g, "DeleteObject", editBrush)
		}
		if soloMeter != 0 {
			com(soloMeter, 2)
		}
		if audioDevice != 0 {
			com(audioDevice, 2)
		}
		save()
		if engine != nil {
			engine.Process.Kill()
		}
		method(controls, "stop")
		call(u, "PostQuitMessage", 0)
		return 0
	}
	return call(u, "DefWindowProcW", h, uintptr(m), w, l)
}
func main() {
	runtime.LockOSThread()
	enableDPI()
	load()
	if f, e := openCrashLog(); e == nil {
		debug.SetCrashOutput(f, debug.CrashOptions{})
		f.Close()
	}
	defer cleanupEQ()
	call(o, "CoInitializeEx", 0, 2)
	defer call(o, "CoUninitialize")
	initAudio()
	instance := call(k, "GetModuleHandleW", 0)
	class := str("LumenNativeWindow")
	appIcon := call(u, "LoadIconW", instance, 1)
	wc := wndclass{Proc: syscall.NewCallback(wndproc), Instance: instance, Icon: appIcon, SmallIcon: appIcon, Cursor: call(u, "LoadCursorW", 0, 32512), Name: class}
	wc.Size = uint32(unsafe.Sizeof(wc))
	call(u, "RegisterClassExW", uintptr(unsafe.Pointer(&wc)))
	hwnd = call(u, "CreateWindowExW", 0, class, str("Lúmen"), 0x82070000, 0x80000000, 0x80000000, 1120, 760, 0, 0, instance, 0)
	if hwnd == 0 {
		return
	}
	edit = call(u, "CreateWindowExW", 0, str("EDIT"), str(""), 0x50010080, 205, 91, 400, 28, hwnd, 101, instance, 0)
	call(u, "SendMessageW", edit, 0x1501, 1, str("Buscar / pegar enlace / Client ID"))
	updateEditFont()
	call(u, "SetTimer", hwnd, 1, 50, 0)
	applyTop()
	call(u, "ShowWindow", hwnd, 5)
	call(u, "UpdateWindow", hwnd)
	if _, e := os.Stat(soloPath()); e == nil && readSecret("soloist-key.dpapi") != "" {
		startEngine()
	}
	if cfg.Source != "local" && cfg.Client != "" && readSecret("spotify-refresh.dpapi") != "" {
		sourceSpotify = true
		view = "Spotify"
		invalidate()
	}
	restoreSpotify()
	var m msg
	for int32(call(u, "GetMessageW", uintptr(unsafe.Pointer(&m)), 0, 0, 0)) > 0 {
		call(u, "TranslateMessage", uintptr(unsafe.Pointer(&m)))
		call(u, "DispatchMessageW", uintptr(unsafe.Pointer(&m)))
	}
}

// Lightweight Windows audio-session metering. No PCM recording or FFT.
func refreshSoloMeter() {
	if soloMeter != 0 {
		com(soloMeter, 2)
		soloMeter = 0
	}
	if engine == nil || engine.Process == nil || audioDevice == 0 {
		return
	}
	iid := G("{77AA99A0-1BD6-484F-8BC7-2C654C9A9B6F}")
	var mgr uintptr
	if failed(com(audioDevice, 3, uintptr(unsafe.Pointer(&iid)), 23, 0, uintptr(unsafe.Pointer(&mgr)))) || mgr == 0 {
		return
	}
	defer com(mgr, 2)
	var en uintptr
	if failed(com(mgr, 5, uintptr(unsafe.Pointer(&en)))) || en == 0 {
		return
	}
	defer com(en, 2)
	var n int32
	if failed(com(en, 3, uintptr(unsafe.Pointer(&n)))) {
		return
	}
	control2 := G("{BFB7FF88-7239-4FC9-8FA2-07C950BE9C6D}")
	meterIID := G("{C02216F6-8C67-4B5B-9D00-D008E73E0064}")
	for i := int32(0); i < n; i++ {
		var c, c2 uintptr
		if failed(com(en, 4, uintptr(i), uintptr(unsafe.Pointer(&c)))) || c == 0 {
			continue
		}
		if !failed(com(c, 0, uintptr(unsafe.Pointer(&control2)), uintptr(unsafe.Pointer(&c2)))) && c2 != 0 {
			var pid uint32
			if !failed(com(c2, 14, uintptr(unsafe.Pointer(&pid)))) && int(pid) == engine.Process.Pid {
				com(c, 0, uintptr(unsafe.Pointer(&meterIID)), uintptr(unsafe.Pointer(&soloMeter)))
			}
			com(c2, 2)
		}
		com(c, 2)
		if soloMeter != 0 {
			return
		}
	}
}

// All spectrum dimensions are relative to the drawing width, not fixed screen pixels.
func vizHeightFor(style string, width, windowHeight, height int) int {
	width = max(1, width)
	height = max(25, min(90, height))
	if style == "Desactivado" {
		return 25
	}
	if isCircular(style) {
		return max(1, min(width, min(windowHeight*36/100, int(float64(width)*(.46+float64(height)/180)))))
	}
	return max(1, min(windowHeight/4, int(math.Round(float64(width)*float64(height)/320))))
}
func visualHeightFor(width int) int { return vizHeightFor(cfg.Viz, width, H, cfg.VizHeight) }
func immersiveSize(w, h int) int {
	lo, hi := 1, max(1, w-100)
	for lo < hi {
		m := (lo + hi + 1) / 2
		if m+vizHeightFor(cfg.Viz, m, h, cfg.VizHeight) <= h-250 {
			lo = m
		} else {
			hi = m - 1
		}
	}
	return lo
}
func toggleImmersive() {
	immersive = !immersive
	if immersive {
		call(u, "ShowWindow", edit, 0)
		call(u, "SetFocus", hwnd)
	} else {
		call(u, "ShowWindow", edit, 5)
	}
	invalidate()
}
func drawImmersive() {
	sz := immersiveSize(W, H)
	vh := visualHeightFor(sz)
	x := (W - sz) / 2
	y := max(42, 42+(H-86-42-(sz+vh+12+70))/2)
	name, artist := "Selecciona una canción", ""
	im := cover
	if spotifyMode {
		name, artist, im = spNow.Item.Name, spNow.Item.artist(), spCover
	} else {
		loadCover()
		im = cover
		if current >= 0 && current < len(cfg.Tracks) {
			name, artist = cfg.Tracks[current].Name, cfg.Tracks[current].Artist
		}
	}
	drawCover(x, y, sz, im)
	vy := y + sz + 12
	vizRect = rc(x, vy, sz, vh)
	drawVisualizer(x, vy, sz, vh)
	text(40, vy+vh+10, W-80, 35, name, cfg.FG, 24, true, true)
	text(40, vy+vh+46, W-80, 24, artist, cfg.FG, 15, false, true)
	if chromeVisible {
		button(15, 43, 42, 32, "@collapse", false, toggleImmersive)
		button(W-145, 43, 130, 30, "Pantalla completa", false, toggleFull)
	}
	drawTransport()
}
func applyTop() {
	z := ^uintptr(1)
	if cfg.AlwaysOnTop {
		z = ^uintptr(0)
	}
	call(u, "SetWindowPos", hwnd, z, 0, 0, 0, 0, 0x13)
}
func drawChrome() {
	fill(0, 0, W, 33, cfg.Bg)
	fill(0, 32, W, 1, cfg.Panel)
	text(15, 0, 230, 32, "L U M E N", cfg.Accent, 12, true, false)
	button(W-222, 3, 34, 27, "?", false, showHelp)
	if !chromeVisible {
		return
	}
	icon := "@expand"
	if immersive {
		icon = "@collapse"
	}
	button(W-180, 3, 42, 27, icon, false, toggleImmersive)
	button(W-135, 3, 42, 27, "−", false, func() { call(u, "ShowWindow", hwnd, 6) })
	button(W-90, 3, 42, 27, "□", false, func() {
		if fullscreen {
			toggleFull()
			return
		}
		if call(u, "IsZoomed", hwnd) != 0 {
			call(u, "ShowWindow", hwnd, 9)
		} else {
			call(u, "ShowWindow", hwnd, 3)
		}
	})
	button(W-45, 3, 42, 27, "×", false, func() { call(u, "PostMessageW", hwnd, 0x10, 0, 0) })
}

type point struct{ X, Y int32 }

func updateChrome() {
	var pt point
	call(u, "GetCursorPos", uintptr(unsafe.Pointer(&pt)))
	call(u, "ScreenToClient", hwnd, uintptr(unsafe.Pointer(&pt)))
	v := pt.X >= 0 && pt.X < int32(W) && pt.Y >= 0 && pt.Y < 80
	if v != chromeVisible {
		chromeVisible = v
		invalidate()
	}
}
func hitWindow(h, l uintptr) uintptr {
	pt := point{int32(int16(l & 65535)), int32(int16((l >> 16) & 65535))}
	call(u, "ScreenToClient", h, uintptr(unsafe.Pointer(&pt)))
	var r Rect
	call(u, "GetClientRect", h, uintptr(unsafe.Pointer(&r)))
	if !fullscreen && call(u, "IsZoomed", h) == 0 {
		left, right, top, bottom := pt.X < 6, pt.X >= r.R-6, pt.Y < 6, pt.Y >= r.B-6
		switch {
		case top && left:
			return 13
		case top && right:
			return 14
		case bottom && left:
			return 16
		case bottom && right:
			return 17
		case left:
			return 10
		case right:
			return 11
		case top:
			return 12
		case bottom:
			return 15
		}
	}
	if pt.Y < 33 && pt.X < r.R-226 && !fullscreen {
		return 2
	}
	return 1
}

type monitorInfo struct {
	Size          uint32
	Monitor, Work Rect
	Flags         uint32
}

func getMonitor(h uintptr) monitorInfo {
	mi := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	m := call(u, "MonitorFromWindow", h, 2)
	call(u, "GetMonitorInfoW", m, uintptr(unsafe.Pointer(&mi)))
	return mi
}
func setMaxBounds(h uintptr, p *minmax) {
	mi := getMonitor(h)
	if mi.Work.R > mi.Work.L {
		p.MaxPos = [2]int32{mi.Work.L - mi.Monitor.L, mi.Work.T - mi.Monitor.T}
		p.MaxSize = [2]int32{mi.Work.R - mi.Work.L, mi.Work.B - mi.Work.T}
	}
}
func toggleFull() {
	if !fullscreen {
		wasMax = call(u, "IsZoomed", hwnd) != 0
		if wasMax {
			call(u, "ShowWindow", hwnd, 9)
		}
		call(u, "GetWindowRect", hwnd, uintptr(unsafe.Pointer(&savedWindow)))
		m := getMonitor(hwnd).Monitor
		fullscreen = true
		call(u, "SetWindowPos", hwnd, 0, uintptr(m.L), uintptr(m.T), uintptr(m.R-m.L), uintptr(m.B-m.T), 0x34)
	} else {
		fullscreen = false
		r := savedWindow
		call(u, "SetWindowPos", hwnd, 0, uintptr(r.L), uintptr(r.T), uintptr(r.R-r.L), uintptr(r.B-r.T), 0x34)
		if wasMax {
			call(u, "ShowWindow", hwnd, 3)
		}
	}
	invalidate()
}

type playlistRow struct {
	Track    SPTrack
	Position int
}

func openPlaylist(uri, name string) {
	spQueueView = false
	if spAccess == "" {
		setStatus("Conecta Spotify primero.")
		return
	}
	uri = playlistURI(uri)
	if uri == "" {
		return
	}
	searchGeneration++
	detailURI, detailName, detailTracks, detailLoading = uri, name, nil, true
	detailGeneration++
	gen := detailGeneration
	scroll = 0
	setEdit("")
	setStatus("Cargando canciones...")
	token := spAccess
	id := strings.TrimPrefix(uri, "spotify:playlist:")
	go func() {
		var rows []playlistRow
		var err error
		for offset := 0; offset < 100000; {
			var page struct {
				Items []struct {
					Item  SPTrack
					Track SPTrack
				}
				Next string
			}
			var b []byte
			b, err = spReq(token, "GET", fmt.Sprintf("/playlists/%s/items?limit=50&offset=%d", id, offset), nil)
			if err != nil {
				break
			}
			err = json.Unmarshal(b, &page)
			if err != nil {
				break
			}
			for i, r := range page.Items {
				t := r.Item
				if t.URI == "" {
					t = r.Track
				}
				if strings.HasPrefix(t.URI, "spotify:track:") {
					rows = append(rows, playlistRow{t, offset + i})
				}
			}
			if len(page.Items) == 0 || page.Next == "" {
				break
			}
			offset += len(page.Items)
		}
		post(func() {
			if gen != detailGeneration {
				return
			}
			detailLoading = false
			detailTracks = rows
			if err != nil {
				if strings.Contains(err.Error(), "HTTP 403") {
					setStatus("Spotify solo permite ver canciones de playlists propias o colaborativas.")
				} else {
					setStatus(shortErr(err))
				}
				return
			}
			setStatus(fmt.Sprintf("%d canciones cargadas", len(rows)))
		})
	}()
}
func drawPlaylistDetail(x, w int) {
	button(x, 130, 100, 32, "← Volver", false, func() {
		detailURI = ""
		detailGeneration++
		spListMode = true
		scroll = 0
		setEdit("")
		setStatus("Mis playlists")
	})
	button(x+105, 130, w-105, 32, "▶ Reproducir playlist", true, func() { playSP(map[string]any{"context_uri": detailURI}) })
	text(x, 169, w, 30, detailName, cfg.FG, 21, true, false)
	text(x, 201, w, 25, "Clic para reproducir · + para añadir a la cola", cfg.Accent, 12, false, false)
	if detailLoading {
		text(x, 230, w, 35, "Cargando canciones...", cfg.FG, 14, false, false)
		return
	}
	q := strings.ToLower(editText())
	rows := make([]playlistRow, 0, len(detailTracks))
	for _, r := range detailTracks {
		if q == "" || strings.Contains(strings.ToLower(r.Track.Name+" "+r.Track.artist()), q) {
			rows = append(rows, r)
		}
	}
	n := max(0, (H-125-232)/42)
	scroll = min(scroll, max(0, len(rows)-n))
	uri := detailURI
	for i := scroll; i < len(rows) && i < scroll+n; i++ {
		r := rows[i]
		t := r.Track
		yy := 232 + (i-scroll)*42
		fill(x, yy, w, 39, cfg.Panel)
		if t.URI == spNow.Item.URI && spotifyMode {
			fill(x, yy, 3, 39, cfg.Accent)
		}
		text(x+5, yy, 27, 39, fmt.Sprint(r.Position+1), cfg.Accent, 11, false, true)
		drawThumb(x+33, yy+3, t)
		text(x+73, yy, w-176, 23, t.Name, cfg.FG, cfg.Size, true, false)
		text(x+73, yy+23, w-176, 16, t.artist(), cfg.FG, 11, false, false)
		text(x+w-96, yy, 48, 39, fmtTime(float64(t.Duration)/1000), cfg.FG, 12, false, true)
		region(x, yy, w-48, 39, func() { playSP(playlistTrackBody(uri, t.URI)) })
		button(x+w-44, yy+3, 40, 33, "+", false, func() { addSPQueue(t) })
	}
	if len(rows) == 0 {
		text(x, 232, w, 45, "No hay canciones disponibles en esta vista.", cfg.FG, 13, false, false)
	}
}

var thumbs = map[string][]byte{}
var thumbOrder []string
var thumbBusy bool

func drawThumb(x, y int, t SPTrack) {
	fill(x, y, 33, 33, cfg.Bg)
	if len(t.Album.Images) == 0 {
		return
	}
	u := t.Album.Images[len(t.Album.Images)-1].URL
	if u == "" {
		return
	}
	if pix, ok := thumbs[u]; ok {
		if len(pix) == 0 {
			return
		}
		var bi [40]byte
		binary.LittleEndian.PutUint32(bi[:], 40)
		binary.LittleEndian.PutUint32(bi[4:], 32)
		neg := int32(-32)
		binary.LittleEndian.PutUint32(bi[8:], uint32(neg))
		binary.LittleEndian.PutUint16(bi[12:], 1)
		binary.LittleEndian.PutUint16(bi[14:], 32)
		call(g, "StretchDIBits", dc, uintptr(x), uintptr(y), 33, 33, 0, 0, 32, 32, uintptr(unsafe.Pointer(&pix[0])), uintptr(unsafe.Pointer(&bi[0])), 0, 0x00CC0020)
		return
	}
	if thumbBusy {
		return
	}
	thumbBusy = true
	go func() {
		var pix []byte
		if strings.HasPrefix(u, "https://") {
			r, e := spHTTP.Get(u)
			if e == nil {
				b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
				r.Body.Close()
				if im := decodeImage(b); im != nil {
					pix = make([]byte, 32*32*4)
					z := im.Bounds()
					for yy := 0; yy < 32; yy++ {
						for xx := 0; xx < 32; xx++ {
							r, g, b, _ := im.At(z.Min.X+xx*z.Dx()/32, z.Min.Y+yy*z.Dy()/32).RGBA()
							i := (yy*32 + xx) * 4
							pix[i], pix[i+1], pix[i+2] = byte(b>>8), byte(g>>8), byte(r>>8)
						}
					}
				}
			}
		}
		post(func() {
			thumbBusy = false
			if len(thumbOrder) >= 96 {
				delete(thumbs, thumbOrder[0])
				thumbOrder = thumbOrder[1:]
			}
			thumbs[u] = pix
			thumbOrder = append(thumbOrder, u)
		})
	}()
}

// Native rendering and interaction improvements.
func enableDPI() {
	p := u.NewProc("SetProcessDpiAwarenessContext")
	if p.Find() == nil {
		r, _, _ := p.Call(^uintptr(3))
		if r != 0 {
			return
		}
	}
	call(u, "SetProcessDPIAware")
}
func mixColor(a, b string, t float64) string {
	x, y := rgb(a), rgb(b)
	var v uintptr
	for i := 0; i < 3; i++ {
		shift := uint(i * 8)
		q := float64((x>>shift)&255)*(1-t) + float64((y>>shift)&255)*t
		v |= uintptr(q) << shift
	}
	return hexColor(v)
}
func updateEditFont() {
	if edit == 0 {
		return
	}
	key := fmt.Sprintf("%s/%d", cfg.Font, cfg.Size)
	if key == editFontKey {
		return
	}
	f := call(g, "CreateFontW", uintptr(-cfg.Size), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0, str(cfg.Font))
	if f == 0 {
		return
	}
	call(u, "SendMessageW", edit, 0x30, f, 1)
	if editFont != 0 {
		call(g, "DeleteObject", editFont)
	}
	editFont = f
	editFontKey = key
}
func updateHover(x, y int) {
	r := Rect{}
	for i := len(hits) - 1; i >= 0; i-- {
		q := hits[i].r
		if x >= int(q.L) && x < int(q.R) && y >= int(q.T) && y < int(q.B) {
			r = q
			break
		}
	}
	if r != mouseHit {
		mouseHit = r
		invalidate()
	}
}
func linePoints(ps []point, c string, width int) {
	if len(ps) < 2 {
		return
	}
	pen := call(g, "CreatePen", 0, uintptr(width), rgb(c))
	old := call(g, "SelectObject", dc, pen)
	call(g, "Polyline", dc, uintptr(unsafe.Pointer(&ps[0])), uintptr(len(ps)))
	call(g, "SelectObject", dc, old)
	call(g, "DeleteObject", pen)
}
func drawExpandIcon(x, y int, c string, collapse bool) {
	for _, sx := range []int{-1, 1} {
		for _, sy := range []int{-1, 1} {
			a, b := 8, 3
			if collapse {
				a, b = 3, 8
			}
			linePoints([]point{{int32(x + sx*a), int32(y + sy*b)}, {int32(x + sx*a), int32(y + sy*a)}, {int32(x + sx*b), int32(y + sy*a)}}, c, 2)
		}
	}
}

// Short original synthesized PCM sounds, played asynchronously from stable buffers.
var touchCache = map[string][]byte{}

func playTouch(profile string) {
	if profile == "Silencio" || cfg.TouchVolume <= 0 {
		return
	}
	key := fmt.Sprintf("%s/%d", profile, cfg.TouchVolume)
	b := touchCache[key]
	if b == nil {
		call(winmm, "PlaySoundW", 0, 0, 0)
		if len(touchCache) > 20 {
			touchCache = map[string][]byte{}
		}
		b = makeTouch(profile, cfg.TouchVolume)
		touchCache[key] = b
	}
	if len(b) > 0 {
		call(winmm, "PlaySoundW", uintptr(unsafe.Pointer(&b[0])), 0, 0x7)
	}
}
func wavHeader(n, rate, ch, bits int) []byte {
	b := make([]byte, 44)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(n+36))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], uint16(ch))
	binary.LittleEndian.PutUint32(b[24:], uint32(rate))
	binary.LittleEndian.PutUint32(b[28:], uint32(rate*ch*bits/8))
	binary.LittleEndian.PutUint16(b[32:], uint16(ch*bits/8))
	binary.LittleEndian.PutUint16(b[34:], uint16(bits))
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(n))
	return b
}
func makeTouch(profile string, vol int) []byte {
	rate := 24000
	seconds, f1, f2, decay := .10, 520., 780., 38.
	switch profile {
	case "Cristal":
		seconds, f1, f2, decay = .16, 660, 990, 30
	case "Ambient":
		seconds, f1, f2, decay = .23, 330, 495, 19
	case "Futurista":
		seconds, f1, f2, decay = .14, 440, 660, 27
	case "Mecánico":
		seconds, f1, f2, decay = .06, 210, 630, 65
	}
	n := int(seconds * float64(rate))
	b := append(wavHeader(n*2, rate, 1, 16), make([]byte, n*2)...)
	for i := 0; i < n; i++ {
		t := float64(i) / float64(rate)
		env := math.Min(1, t/.009) * math.Exp(-decay*t) * math.Min(1, (seconds-t)/.018)
		v := (.72*math.Sin(2*math.Pi*f1*t) + .23*math.Sin(2*math.Pi*f2*t)) * env * float64(max(0, min(100, vol))) / 100 * .42
		if profile == "Futurista" {
			v *= .8 + .2*math.Sin(2*math.Pi*11*t)
		}
		binary.LittleEndian.PutUint16(b[44+i*2:], uint16(int16(v*32767)))
	}
	return b
}
func drawSoundSettings(x, y, w int) {
	text(x, y, w, 26, "SONIDOS DE INTERACCIÓN", cfg.Accent, 12, true, false)
	y += 32
	for i, n := range []string{"Silencio", "Suave", "Cristal", "Ambient", "Futurista", "Mecánico"} {
		n := n
		button(x+(i%2)*w/2, y+(i/2)*38, w/2-5, 33, n, cfg.Sound == n, func() { cfg.Sound = n; save(); playTouch(n) })
	}
	y += 124
	text(x, y, w, 28, fmt.Sprintf("Volumen de toques: %d%%", cfg.TouchVolume), cfg.FG, cfg.Size, false, false)
	y += 32
	button(x, y, 48, 32, "−", false, func() { cfg.TouchVolume = max(0, cfg.TouchVolume-5); save(); playTouch(cfg.Sound) })
	button(x+54, y, 48, 32, "+", false, func() { cfg.TouchVolume = min(100, cfg.TouchVolume+5); save(); playTouch(cfg.Sound) })
	button(x+110, y, w-110, 32, "Escuchar muestra", false, func() { playTouch(cfg.Sound) })
}

// WASAPI shared-mode output loopback, processed in RAM only. No microphone,
// recording, or fabricated frequencies. The default endpoint is a system mix.
const fftN = 2048
const spectrumN = 40

type spectrumFrame struct {
	DB   [spectrumN]float64
	Wave [128]float64
	RMS  float64
	At   time.Time
}

var specMu sync.Mutex
var specLatest spectrumFrame
var specDisplay [spectrumN]float64
var waveDisplay [128]float64
var vizAngle float64
var waveEnvelope float64
var capCancel chan struct{}
var capDone chan struct{}
var capRetry time.Time

func stopCapture() {
	if capCancel != nil {
		close(capCancel)
		capCancel = nil
	}
}
func updateCapture(want bool) {
	if !want {
		stopCapture()
		return
	}
	if capDone != nil {
		select {
		case <-capDone:
			capDone = nil
			capCancel = nil
			capRetry = time.Now().Add(2 * time.Second)
		default:
			return
		}
	}
	if time.Now().Before(capRetry) {
		return
	}
	capCancel = make(chan struct{})
	capDone = make(chan struct{})
	stop, done := capCancel, capDone
	go func() { defer close(done); loopback(stop) }()
}
func dbValue(v float64) float64 { return 20 * math.Log10(math.Max(v, 1e-8)) }
func fft(a []complex128) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for k := 2; k <= n; k *= 2 {
		ang := -2 * math.Pi / float64(k)
		step := complex(math.Cos(ang), math.Sin(ang))
		for i := 0; i < n; i += k {
			w := complex(1, 0)
			for j := 0; j < k/2; j++ {
				x, y := a[i+j], w*a[i+j+k/2]
				a[i+j], a[i+j+k/2] = x+y, x-y
				w *= step
			}
		}
	}
}
func analyzeSamples(samples *[fftN]float64, rate int) spectrumFrame {
	var f spectrumFrame
	var a [fftN]complex128
	sum := 0.
	for i, v := range samples {
		sum += v * v
		a[i] = complex(v*(.5-.5*math.Cos(2*math.Pi*float64(i)/float64(fftN-1))), 0)
	}
	fft(a[:])
	f.RMS = dbValue(math.Sqrt(sum / fftN))
	top := math.Min(18000, float64(rate)/2)
	lo := math.Max(45, float64(rate)/fftN)
	for i := 0; i < spectrumN; i++ {
		f1 := lo * math.Pow(top/lo, float64(i)/spectrumN)
		f2 := lo * math.Pow(top/lo, float64(i+1)/spectrumN)
		b1 := max(1, int(f1*fftN/float64(rate)))
		b2 := min(fftN/2, max(b1+1, int(math.Ceil(f2*fftN/float64(rate)))))
		v := 0.
		for j := b1; j < b2; j++ {
			v = math.Max(v, math.Hypot(real(a[j]), imag(a[j]))*4/fftN)
		}
		f.DB[i] = dbValue(v)
	}
	// Trigger near a positive zero crossing, then average short groups of actual PCM.
	start := fftN - 768
	for i := start; i < fftN-512; i++ {
		if samples[i] <= 0 && samples[i+1] > 0 {
			start = i
			break
		}
	}
	for i := range f.Wave {
		j := start + i*4
		f.Wave[i] = (samples[j] + samples[j+1] + samples[j+2] + samples[j+3]) / 4
	}
	f.At = time.Now()
	return f
}
func loopback(stop <-chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if failed(call(o, "CoInitializeEx", 0, 0)) {
		return
	}
	defer call(o, "CoUninitialize")
	en := create("{BCDE0395-E52F-467C-8E3D-C4579291692E}", "{A95664D2-9614-4F35-A746-DE8DB63617E6}")
	if en == 0 {
		return
	}
	defer com(en, 2)
	var dev uintptr
	if failed(com(en, 4, 0, 1, uintptr(unsafe.Pointer(&dev)))) || dev == 0 {
		return
	}
	defer com(dev, 2)
	iid := G("{1CB9AD4C-DBFA-4c32-B178-C2F568A703B2}")
	var client uintptr
	if failed(com(dev, 3, uintptr(unsafe.Pointer(&iid)), 23, 0, uintptr(unsafe.Pointer(&client)))) || client == 0 {
		return
	}
	defer com(client, 2)
	var fmtPtr uintptr
	if failed(com(client, 8, uintptr(unsafe.Pointer(&fmtPtr)))) || fmtPtr == 0 {
		return
	}
	defer call(o, "CoTaskMemFree", fmtPtr)
	fmtb := unsafe.Slice((*byte)(unsafe.Pointer(fmtPtr)), 18)
	tag := binary.LittleEndian.Uint16(fmtb)
	channels := int(binary.LittleEndian.Uint16(fmtb[2:]))
	rate := int(binary.LittleEndian.Uint32(fmtb[4:]))
	align := int(binary.LittleEndian.Uint16(fmtb[12:]))
	bits := int(binary.LittleEndian.Uint16(fmtb[14:]))
	if tag == 0xfffe && binary.LittleEndian.Uint16(fmtb[16:]) >= 22 {
		tag = binary.LittleEndian.Uint16(unsafe.Slice((*byte)(unsafe.Pointer(fmtPtr)), 40)[24:])
	}
	if channels < 1 || channels > 32 || rate < 8000 || rate > 384000 || align < channels*(bits/8) || align > 256 || !((tag == 3 && bits == 32) || (tag == 1 && (bits == 16 || bits == 24 || bits == 32))) {
		return
	}
	if failed(com(client, 3, 0, 0x20000, 1000000, 0, fmtPtr, 0)) {
		return
	}
	capIID := G("{C8ADBD64-E71E-48a0-A4DE-185C395CD317}")
	var cap uintptr
	if failed(com(client, 14, uintptr(unsafe.Pointer(&capIID)), uintptr(unsafe.Pointer(&cap)))) || cap == 0 {
		return
	}
	defer com(cap, 2)
	if failed(com(client, 10)) {
		return
	}
	defer com(client, 11)
	timer := time.NewTicker(20 * time.Millisecond)
	defer timer.Stop()
	var ring [fftN]float64
	var ordered [fftN]float64
	idx, count := 0, 0
	last := time.Now()
	lastPacket := last
	for {
		select {
		case <-stop:
			return
		case <-timer.C:
		}
		for {
			var next uint32
			if failed(com(cap, 5, uintptr(unsafe.Pointer(&next)))) {
				return
			}
			if next == 0 {
				break
			}
			var data uintptr
			var frames, flags uint32
			var pos, qpc uint64
			if failed(com(cap, 3, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)), uintptr(unsafe.Pointer(&flags)), uintptr(unsafe.Pointer(&pos)), uintptr(unsafe.Pointer(&qpc)))) {
				return
			}
			if frames > uint32(rate*2) {
				com(cap, 4, uintptr(frames))
				return
			}
			var raw []byte
			if data != 0 && flags&2 == 0 {
				raw = unsafe.Slice((*byte)(unsafe.Pointer(data)), int(frames)*align)
			}
			for j := 0; j < int(frames); j++ {
				v := 0.
				if raw != nil {
					for ch := 0; ch < channels; ch++ {
						b := raw[j*align+ch*(bits/8):]
						switch {
						case tag == 3:
							v += float64(math.Float32frombits(binary.LittleEndian.Uint32(b)))
						case bits == 16:
							v += float64(int16(binary.LittleEndian.Uint16(b))) / 32768
						case bits == 24:
							q := int32(b[0]) | int32(b[1])<<8 | int32(b[2])<<16
							v += float64(q<<8>>8) / 8388608
						case bits == 32:
							v += float64(int32(binary.LittleEndian.Uint32(b))) / 2147483648
						}
					}
					v /= float64(channels)
				}
				if math.IsNaN(v) || math.IsInf(v, 0) {
					v = 0
				}
				ring[idx] = v
				idx = (idx + 1) % fftN
				count++
			}
			if failed(com(cap, 4, uintptr(frames))) {
				return
			}
			lastPacket = time.Now()
		}
		if time.Since(last) >= 45*time.Millisecond && count >= fftN {
			copy(ordered[:], ring[idx:])
			copy(ordered[fftN-idx:], ring[:idx])
			f := analyzeSamples(&ordered, rate)
			specMu.Lock()
			specLatest = f
			specMu.Unlock()
			last = time.Now()
			count = fftN / 2
		}
		if time.Since(lastPacket) > 350*time.Millisecond {
			specMu.Lock()
			specLatest = spectrumFrame{}
			specMu.Unlock()
			count = 0
		}
	}
}
func updateSpectrum(active bool) {
	specMu.Lock()
	f := specLatest
	specMu.Unlock()
	live := active && time.Since(f.At) < 250*time.Millisecond && f.RMS >= -float64(max(35, min(80, cfg.VizThreshold)))
	// Fixed dB mapping; no auto amplification of background noise.
	gain := 20 * math.Log10(float64(max(50, min(400, cfg.VizGain)))/100)
	floor := -float64(max(35, min(80, cfg.VizThreshold)))
	smooth := float64(max(0, min(90, cfg.VizSmooth))) / 100
	for i := range specDisplay {
		v := 0.
		if live {
			// Compensate only the display for typical high-frequency rolloff; no audio EQ.
			tilt := 9 * float64(i) / float64(spectrumN-1)
			v = math.Max(0, math.Min(1, (f.DB[i]+gain+tilt-floor)/(-10-floor)))
			v = math.Pow(v, .9)
		}
		a := 1 - smooth
		if v > specDisplay[i] {
			a = math.Max(.55, a)
		}
		if !live {
			a = math.Max(.28, a)
		}
		specDisplay[i] += (v - specDisplay[i]) * a
		if specDisplay[i] < .006 {
			specDisplay[i] = 0
		}
	}
	// Smooth the waveform amplitude rather than averaging unrelated PCM phases.
	target := 0.
	for _, v := range f.Wave {
		if live {
			target = math.Max(target, math.Abs(v))
		}
	}
	waveEnvelope += (target - waveEnvelope) * math.Max(.15, 1-smooth)
	for i := range waveDisplay {
		v := 0.
		if live && target > 0 {
			v = math.Max(-1, math.Min(1, f.Wave[i]/target*waveEnvelope*float64(cfg.VizGain)/100*2.4))
		}
		waveDisplay[i] = v
	}
	if live && isCircular(cfg.Viz) && cfg.VizRotate {
		vizAngle = math.Mod(vizAngle+math.Pi/300, 2*math.Pi)
	}
}

// A fixed count and fractional gap keep the same silhouette when resized.
const barCount = 39

func barGeometry(i, n, width, gap, stroke int) (left, barWidth int) {
	slot := float64(width) / float64(n)
	fraction := (1 - (.06 + .07*float64(max(1, min(8, gap))))) * (.76 + .06*float64(max(1, min(4, stroke))))
	l := int(math.Round((float64(i) + .5 - .5*fraction) * slot))
	r := int(math.Round((float64(i) + .5 + .5*fraction) * slot))
	l = max(0, min(width-1, l))
	r = max(l+1, min(width, r))
	return l, r - l
}
func spectrumAt(f float64) float64 {
	f = math.Max(0, math.Min(float64(spectrumN-1), f))
	j := int(f)
	k := min(spectrumN-1, j+1)
	return specDisplay[j] + (specDisplay[k]-specDisplay[j])*(f-float64(j))
}
func circularValue(i, n int) float64 {
	t := float64(i%(n/2)) / float64(n/2)
	if t > .5 {
		t = 1 - t
	}
	return spectrumAt(t * 2 * float64(spectrumN-1))
}
func radialPoint(cx, cy, r, a float64) point {
	return point{int32(math.Round(cx + r*math.Cos(a))), int32(math.Round(cy + r*math.Sin(a)))}
}
func drawVisualizer(x, y, w, h int) {
	fill(x, y, w, h, cfg.Bg)
	if cfg.Viz == "Desactivado" || w < 10 || h < 8 {
		return
	}
	c := cfg.VizColor
	if c == "" {
		c = cfg.Accent
	}
	stroke := max(1, min(4, cfg.VizStroke))
	// Scale stroke as well, with a small cap to keep the outlines clean.
	lineWidth := max(1, min(7, int(math.Round(float64(stroke)*float64(w)/360))))
	if cfg.Viz == "Onda" || cfg.Viz == "Pulsos" {
		var ps [128]point
		for i, v := range waveDisplay {
			if cfg.Viz == "Pulsos" {
				v = math.Abs(v)
				ps[i] = point{int32(x + i*(w-1)/127), int32(y + h - 2 - int(v*float64(h-4)))}
			} else {
				ps[i] = point{int32(x + i*(w-1)/127), int32(y + h/2 - int(v*float64(h/2-2)))}
			}
		}
		linePoints(ps[:], c, lineWidth)
		return
	}
	if isCircular(cfg.Viz) {
		cx, cy := float64(x)+float64(w)/2, float64(y)+float64(h)/2
		d := float64(min(w, h))
		radius := d * .34
		length := math.Max(0, d*.15-float64(lineWidth+3))
		angle := 0.
		if cfg.VizRotate {
			angle = vizAngle
		}
		var ring [161]point
		for i := range ring {
			a := 2*math.Pi*float64(i)/160 + angle
			ring[i] = radialPoint(cx, cy, radius, a)
		}
		linePoints(ring[:], mixColor(cfg.Bg, c, .32), 1)
		if cfg.Viz == "Circular" {
			var outline [161]point
			for i := range outline {
				a := 2*math.Pi*float64(i)/160 + angle
				outline[i] = radialPoint(cx, cy, radius+circularValue(i, 160)*length, a)
			}
			linePoints(outline[:], mixColor(cfg.Bg, c, .22), lineWidth+4)
			linePoints(outline[:], c, lineWidth+1)
		} else {
			// Batched GDI line segments, without a brush/pen allocation per bar.
			n := max(32, 96-8*(max(1, min(8, cfg.VizGap))-1))
			var ps [192]point
			var counts [96]uint32
			used := 0
			for i := 0; i < n; i++ {
				v := circularValue(i, n)
				if v < .012 {
					continue
				}
				a := 2*math.Pi*float64(i)/float64(n) + angle
				ps[2*used] = radialPoint(cx, cy, radius, a)
				ps[2*used+1] = radialPoint(cx, cy, radius+v*length, a)
				counts[used] = 2
				used++
			}
			if used > 0 {
				pen := call(g, "CreatePen", 0, uintptr(lineWidth), rgb(c))
				old := call(g, "SelectObject", dc, pen)
				call(g, "PolyPolyline", dc, uintptr(unsafe.Pointer(&ps[0])), uintptr(unsafe.Pointer(&counts[0])), uintptr(used))
				call(g, "SelectObject", dc, old)
				call(g, "DeleteObject", pen)
			}
		}
		return
	}
	br := call(g, "CreateSolidBrush", rgb(c))
	defer call(g, "DeleteObject", br)
	for i := 0; i < barCount; i++ {
		f := float64(absInt(2*i-(barCount-1))) * float64(spectrumN-1) / float64(barCount-1)
		v := spectrumAt(f)
		if v < .008 {
			continue
		}
		bh := max(1, int(math.Round(v*float64(h-3))))
		offset, bw := barGeometry(i, barCount, w, cfg.VizGap, stroke)
		yy := y + h - 1 - bh
		if cfg.Viz == "Simétrico" {
			yy = y + (h-bh)/2
		}
		r := rc(x+offset, yy, bw, bh)
		call(u, "FillRect", dc, uintptr(unsafe.Pointer(&r)), br)
	}
}
func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// Optional local equalizer. Media Foundation decodes a local file to PCM, and
// eight peaking biquads are applied to a temporary WAV. Flat mode bypasses all
// processing. Spotify and direct network streams are never altered.
var eqFreqs = [8]int{60, 170, 310, 600, 1000, 3000, 6000, 12000}
var eqPresets = []struct {
	Name  string
	Gains [8]int
}{
	{"Predeterminado", [8]int{}}, {"Graves", [8]int{6, 4, 2, 0, 0, 0, 0, 0}}, {"Rock", [8]int{4, 3, -2, -1, 1, 2, 4, 3}}, {"Vocal", [8]int{-3, -1, 1, 3, 4, 3, 0, -2}}, {"Electrónica", [8]int{5, 3, 0, -2, 0, 2, 4, 5}},
}
var eqCancel context.CancelFunc
var eqGeneration int
var eqPreparing bool
var eqTempDir string
var eqCurrentFile string
var eqApplied [8]int
var eqWorker sync.WaitGroup
var eqRenderMu sync.Mutex

func cancelEQ() {
	if eqCancel != nil {
		eqCancel()
		eqCancel = nil
	}
	eqGeneration++
	eqPreparing = false
	eqKeepPlaying = false
}
func cleanupEQ() {
	cancelEQ()
	eqWorker.Wait()
	if eqTempDir != "" {
		os.RemoveAll(eqTempDir)
	}
}
func drawEQ(x, y, w int) {
	text(x, y, w, 24, "ECUALIZADOR · ARCHIVOS LOCALES", cfg.Accent, 12, true, false)
	y += 28
	for i, p := range eqPresets {
		p := p
		button(x+(i%3)*w/3, y+(i/3)*30, w/3-3, 27, p.Name, cfg.EQ == p.Gains, func() {
			cfg.EQ = p.Gains
			queueEQ()
		})
	}
	y += 64
	for i, f := range eqFreqs {
		i := i
		label := fmt.Sprintf("%d Hz", f)
		if f >= 1000 {
			label = fmt.Sprintf("%g kHz", float64(f)/1000)
		}
		text(x, y, 62, 25, label, cfg.FG, 12, false, false)
		text(x+w-53, y, 53, 25, fmt.Sprintf("%+d dB", cfg.EQ[i]), cfg.FG, 12, false, true)
		sx, sw := x+68, max(20, w-125)
		fill(sx, y+10, sw, 4, cfg.Panel)
		center := sx + sw/2
		knob := sx + (cfg.EQ[i]+12)*sw/24
		fill(min(center, knob), y+10, max(1, absInt(center-knob)), 4, cfg.Accent)
		fill(knob-2, y+5, 5, 14, cfg.Accent)
		eqSliders = append(eqSliders, eqSlider{rc(sx, y, sw+1, 25), i})
		region(sx, y, sw+1, 25, func() {})
		y += 27
	}
	button(x, y, w/2-3, 28, "Restablecer · 0 dB", false, func() { cfg.EQ = [8]int{}; save(); applyEQCurrent() })
	button(x+w/2, y, w/2, 28, "Aplicar al archivo", false, applyEQCurrent)
	y += 32
	msg := "Local: arrastra una banda. Se aplica automáticamente. Spotify: sin EQ."
	if spotifyMode {
		msg = "Spotify no admite este EQ. Ajustes guardados para archivos locales."
	} else if eqPreparing {
		msg = "Preparando el archivo con EQ…"
	} else if cfg.EQ != eqApplied && current >= 0 {
		msg = "Actualizando el EQ local…"
	}
	text(x, y, w, 25, msg, cfg.FG, 11, false, false)
}
func applyEQCurrent() {
	if spotifyMode || current < 0 || current >= len(cfg.Tracks) {
		setStatus("EQ guardado para archivos locales.")
		return
	}
	eqDue = time.Time{}
	if !eqPreparing && eqApplied == cfg.EQ {
		return
	}
	pos := num(prop(controls, "currentPosition"))
	if eqPreparing && !eqKeepPlaying {
		startLocalEQMode(current, 0, true, false)
		return
	}
	startLocalEQMode(current, pos, playing(), true)
}
func setLocalURL(path string, pos float64, play bool) {
	method(controls, "stop")
	put(player, "URL", bstr(path))
	if play {
		method(controls, "play")
	} else {
		method(controls, "pause")
	}
	if pos > 0 {
		put(controls, "currentPosition", vd(pos))
	}
	wasPlaying = false
}
func startLocalEQ(i int, pos float64, play bool) {
	eqDue = time.Time{}
	startLocalEQMode(i, pos, play, false)
}
func startLocalEQMode(i int, pos float64, play, keepPlaying bool) {
	cancelEQ()
	if i < 0 || i >= len(cfg.Tracks) {
		return
	}
	path := cfg.Tracks[i].Path
	gains := cfg.EQ
	if gains == ([8]int{}) || strings.HasPrefix(strings.ToLower(path), "http://") || strings.HasPrefix(strings.ToLower(path), "https://") {
		setLocalURL(path, pos, play)
		if eqCurrentFile != "" {
			os.Remove(eqCurrentFile)
			eqCurrentFile = ""
		}
		eqApplied = [8]int{}
		setStatus(cfg.Tracks[i].Name)
		return
	}
	if eqTempDir == "" {
		d, e := os.MkdirTemp(dataDir, "eq-")
		if e != nil {
			setLocalURL(path, pos, play)
			setStatus("No se pudo crear archivo temporal EQ; audio original.")
			return
		}
		eqTempDir = d
	}
	if !keepPlaying {
		method(controls, "stop")
		wasPlaying = false
	}
	eqPreparing = true
	eqKeepPlaying = keepPlaying
	ctx, cancel := context.WithCancel(context.Background())
	eqCancel = cancel
	gen := eqGeneration
	out := filepath.Join(eqTempDir, fmt.Sprintf("track-%d.wav", gen))
	setStatus("Preparando EQ local… (el original no se modifica)")
	eqWorker.Add(1)
	go func() {
		defer eqWorker.Done()
		eqRenderMu.Lock()
		if ctx.Err() != nil {
			eqRenderMu.Unlock()
			return
		}
		e := renderLocalEQ(ctx, path, out, gains)
		eqRenderMu.Unlock()
		if ctx.Err() != nil {
			os.Remove(out)
			return
		}
		post(func() {
			if gen != eqGeneration || spotifyMode || current != i {
				os.Remove(out)
				return
			}
			eqPreparing = false
			eqCancel = nil
			if keepPlaying {
				pos = num(prop(controls, "currentPosition"))
				play = playing()
			}
			if e != nil {
				os.Remove(out)
				setLocalURL(path, pos, play)
				eqApplied = [8]int{}
				setStatus("EQ no disponible para este archivo; audio original.")
				return
			}
			old := eqCurrentFile
			setLocalURL(out, pos, play)
			eqCurrentFile = out
			eqApplied = gains
			if old != "" {
				os.Remove(old)
			}
			setStatus(cfg.Tracks[i].Name + " · EQ local activo")
		})
	}()
}

type biquad struct{ b0, b1, b2, a1, a2, z1, z2 float64 }

func newPeak(rate, freq, gain float64) biquad {
	if gain == 0 || freq >= rate*.49 {
		return biquad{b0: 1}
	}
	A := math.Pow(10, gain/40)
	w := 2 * math.Pi * freq / rate
	alpha := math.Sin(w) / (2 * 1.1)
	a0 := 1 + alpha/A
	return biquad{b0: (1 + alpha*A) / a0, b1: -2 * math.Cos(w) / a0, b2: (1 - alpha*A) / a0, a1: -2 * math.Cos(w) / a0, a2: (1 - alpha/A) / a0}
}
func (b *biquad) process(x float64) float64 {
	y := b.b0*x + b.z1
	b.z1 = b.b1*x - b.a1*y + b.z2
	b.z2 = b.b2*x - b.a2*y
	return y
}
func renderLocalEQ(ctx context.Context, source, out string, gains [8]int) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if failed(call(o, "CoInitializeEx", 0, 0)) {
		return fmt.Errorf("COM")
	}
	defer call(o, "CoUninitialize")
	if mfplat.NewProc("MFStartup").Find() != nil || mfreadwrite.NewProc("MFCreateSourceReaderFromURL").Find() != nil {
		return fmt.Errorf("Media Foundation no disponible")
	}
	if failed(call(mfplat, "MFStartup", 0x00020070, 0)) {
		return fmt.Errorf("MFStartup")
	}
	defer call(mfplat, "MFShutdown")
	var reader uintptr
	if failed(call(mfreadwrite, "MFCreateSourceReaderFromURL", str(source), 0, uintptr(unsafe.Pointer(&reader)))) || reader == 0 {
		return fmt.Errorf("abrir archivo")
	}
	defer com(reader, 2)
	// MF_SOURCE_READER_ALL_STREAMS and FIRST_AUDIO_STREAM.
	const all = 0xfffffffe
	const audio = 0xfffffffd
	if failed(com(reader, 4, all, 0)) || failed(com(reader, 4, audio, 1)) {
		return fmt.Errorf("selección de audio")
	}
	var media uintptr
	if failed(call(mfplat, "MFCreateMediaType", uintptr(unsafe.Pointer(&media)))) || media == 0 {
		return fmt.Errorf("tipo PCM")
	}
	defer com(media, 2)
	major := G("{48EBA18E-F8C9-4687-BF11-0A74C9F96A8F}")
	sub := G("{F7E34C9A-42E8-4714-B74B-CB29D72C35E5}")
	audioType := G("{73647561-0000-0010-8000-00AA00389B71}")
	pcm := G("{00000001-0000-0010-8000-00AA00389B71}")
	bitsKey := G("{F2DEB57F-40FA-4764-AA33-ED4F2D1FF669}")
	if failed(com(media, 24, uintptr(unsafe.Pointer(&major)), uintptr(unsafe.Pointer(&audioType)))) || failed(com(media, 24, uintptr(unsafe.Pointer(&sub)), uintptr(unsafe.Pointer(&pcm)))) || failed(com(media, 21, uintptr(unsafe.Pointer(&bitsKey)), 16)) || failed(com(reader, 7, audio, 0, media)) {
		return fmt.Errorf("negociar PCM")
	}
	var actual uintptr
	if failed(com(reader, 6, audio, uintptr(unsafe.Pointer(&actual)))) || actual == 0 {
		return fmt.Errorf("formato PCM")
	}
	defer com(actual, 2)
	rateKey := G("{5FAEEAE7-0290-4C31-9E8A-C534F68D9DBA}")
	chKey := G("{37E48BF5-645E-4C5B-89DE-ADA9E29B696A}")
	var rate, ch, bits uint32
	if failed(com(actual, 7, uintptr(unsafe.Pointer(&rateKey)), uintptr(unsafe.Pointer(&rate)))) || failed(com(actual, 7, uintptr(unsafe.Pointer(&chKey)), uintptr(unsafe.Pointer(&ch)))) || failed(com(actual, 7, uintptr(unsafe.Pointer(&bitsKey)), uintptr(unsafe.Pointer(&bits)))) || bits != 16 || rate < 8000 || rate > 192000 || ch < 1 || ch > 2 {
		return fmt.Errorf("PCM incompatible")
	}
	file, e := os.Create(out)
	if e != nil {
		return e
	}
	defer file.Close()
	if _, e = file.Write(wavHeader(0, int(rate), int(ch), 16)); e != nil {
		return e
	}
	filters := make([][8]biquad, int(ch))
	headroom := 0.
	for i, gain := range gains {
		headroom = math.Max(headroom, float64(gain))
		for j := range filters {
			filters[j][i] = newPeak(float64(rate), float64(eqFreqs[i]), float64(gain))
		}
	}
	atten := math.Pow(10, -headroom/20)
	total := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var index, flags uint32
		var timestamp int64
		var sample uintptr
		if failed(com(reader, 9, audio, 0, uintptr(unsafe.Pointer(&index)), uintptr(unsafe.Pointer(&flags)), uintptr(unsafe.Pointer(&timestamp)), uintptr(unsafe.Pointer(&sample)))) {
			return fmt.Errorf("leer PCM")
		}
		if flags&0x20 != 0 {
			if sample != 0 {
				com(sample, 2)
			}
			return fmt.Errorf("formato cambió")
		}
		if sample != 0 {
			var buf uintptr
			r := com(sample, 41, uintptr(unsafe.Pointer(&buf)))
			com(sample, 2)
			if failed(r) || buf == 0 {
				return fmt.Errorf("buffer")
			}
			var addr uintptr
			var maxLen, n uint32
			r = com(buf, 3, uintptr(unsafe.Pointer(&addr)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&n)))
			if failed(r) || addr == 0 || n > 32<<20 {
				if !failed(r) {
					com(buf, 4)
				}
				com(buf, 2)
				return fmt.Errorf("PCM buffer")
			}
			raw := unsafe.Slice((*byte)(unsafe.Pointer(addr)), int(n))
			if len(raw)%int(ch*2) != 0 {
				com(buf, 4)
				com(buf, 2)
				return fmt.Errorf("alineación PCM")
			}
			for j := 0; j < len(raw); j += 2 {
				v := float64(int16(binary.LittleEndian.Uint16(raw[j:]))) / 32768 * atten
				channel := (j / 2) % int(ch)
				for k := range filters[channel] {
					v = filters[channel][k].process(v)
				}
				v = math.Max(-1, math.Min(.999969, v))
				binary.LittleEndian.PutUint16(raw[j:], uint16(int16(v*32768)))
			}
			if total+len(raw) > 1<<30 {
				com(buf, 4)
				com(buf, 2)
				return fmt.Errorf("archivo temporal demasiado grande")
			}
			_, e = file.Write(raw)
			total += len(raw)
			com(buf, 4)
			com(buf, 2)
			if e != nil {
				return e
			}
		}
		if flags&2 != 0 {
			break
		}
	}
	if total == 0 {
		return fmt.Errorf("sin audio")
	}
	_, e = file.Seek(0, 0)
	if e != nil {
		return e
	}
	_, e = file.Write(wavHeader(total, int(rate), int(ch), 16))
	return e
}

func drawVizBuffered(target uintptr) {
	x, y := int(vizRect.L), int(vizRect.T)
	w, h := int(vizRect.R-vizRect.L), int(vizRect.B-vizRect.T)
	if w <= 0 || h <= 0 {
		return
	}
	tmp := call(g, "CreateCompatibleDC", target)
	if tmp == 0 {
		dc = target
		drawVisualizer(x, y, w, h)
		return
	}
	bmp := call(g, "CreateCompatibleBitmap", target, uintptr(w), uintptr(h))
	if bmp == 0 {
		call(g, "DeleteDC", tmp)
		dc = target
		drawVisualizer(x, y, w, h)
		return
	}
	old := call(g, "SelectObject", tmp, bmp)
	dc = tmp
	drawVisualizer(0, 0, w, h)
	call(g, "BitBlt", target, uintptr(x), uintptr(y), uintptr(w), uintptr(h), tmp, 0, 0, 0x00CC0020)
	call(g, "SelectObject", tmp, old)
	call(g, "DeleteObject", bmp)
	call(g, "DeleteDC", tmp)
	dc = target
}

// Lumen 0.9: job-owned playback, transport, and independent volume controls.
var engineJob uintptr

func createEngineJob() (uintptr, error) {
	j := call(k, "CreateJobObjectW", 0, 0)
	if j == 0 {
		return 0, fmt.Errorf("CreateJobObject")
	}
	// JOBOBJECT_EXTENDED_LIMIT_INFORMATION (x64): LimitFlags at offset 16, size 144.
	var info [144]byte
	binary.LittleEndian.PutUint32(info[16:], 0x2000)
	if call(k, "SetInformationJobObject", j, 9, uintptr(unsafe.Pointer(&info[0])), uintptr(len(info))) == 0 {
		call(k, "CloseHandle", j)
		return 0, fmt.Errorf("SetInformationJobObject")
	}
	return j, nil
}
func attachAndResume(job uintptr, pid uint32) error {
	ph := call(k, "OpenProcess", 0x101, 0, uintptr(pid))
	if ph == 0 {
		return fmt.Errorf("OpenProcess")
	}
	defer call(k, "CloseHandle", ph)
	if call(k, "AssignProcessToJobObject", job, ph) == 0 {
		return fmt.Errorf("AssignProcessToJobObject")
	}
	snap := call(k, "CreateToolhelp32Snapshot", 4, 0)
	if snap == ^uintptr(0) || snap == 0 {
		return fmt.Errorf("Thread snapshot")
	}
	defer call(k, "CloseHandle", snap)
	type entry struct {
		Size, Usage, ID, Owner uint32
		Base, Delta            int32
		Flags                  uint32
	}
	e := entry{Size: 28}
	for ok := call(k, "Thread32First", snap, uintptr(unsafe.Pointer(&e))); ok != 0; ok = call(k, "Thread32Next", snap, uintptr(unsafe.Pointer(&e))) {
		if e.Owner != pid {
			continue
		}
		th := call(k, "OpenThread", 2, 0, uintptr(e.ID))
		if th == 0 {
			continue
		}
		r := call(k, "ResumeThread", th)
		call(k, "CloseHandle", th)
		if uint32(r) != 0xffffffff {
			return nil
		}
	}
	return fmt.Errorf("ResumeThread")
}
func openCrashLog() (*os.File, error) {
	p := filepath.Join(dataDir, "crash.log")
	if st, e := os.Stat(p); e == nil && st.Size() > 512*1024 {
		os.Rename(p, p+".old")
	}
	return os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
}
func createLocalPlaylist() {
	name := strings.TrimSpace(editText())
	if name == "" || strings.EqualFold(name, "Biblioteca") || strings.EqualFold(name, "Favoritos") || strings.EqualFold(name, "Spotify") || strings.EqualFold(name, "Personalizar") {
		setStatus("Escribe un nombre nuevo en el campo superior y pulsa + Playlist.")
		call(u, "SetFocus", edit)
		return
	}
	for _, v := range cfg.Lists {
		if strings.EqualFold(v, name) {
			switchView(v)
			return
		}
	}
	cfg.Lists = append(cfg.Lists, name)
	save()
	switchView(name)
	setStatus("Playlist creada. Añade archivos o asigna canciones con +.")
}
func showHelp() {
	call(u, "MessageBoxW", hwnd, str("PRIMER INICIO · LÚMEN\n\nLOCAL: elige Local y añade archivos o carpetas.\n\nSPOTIFY PREMIUM:\n1. En Configuración > Cuenta, descarga Soloist oficial para Windows x64. Extrae soloist.exe y sus archivos junto a Lumen.exe.\n2. Genera tu propia clave Soloist, pulsa Clave Soloist, pégala y guarda.\n3. Desde Spotify en el móvil o PC, misma red, elige Lumen Soloist y reproduce.\n4. Crea tu app Web API en Spotify Developer Dashboard. Redirect URI: http://127.0.0.1:43891/callback. Copia el Client ID, pégalo en Cuenta y pulsa Conectar. Autoriza.\n5. Actualiza equipos, elige Lumen Soloist y abre tus playlists.\n\nComparte el ZIP limpio, no %APPDATA%\\Lumen ni claves. El archivo .go es opcional. Consulta LEEME.txt."), str("Ayuda · Lúmen 1.0"), 0x40)
}
func rounded(x, y, w, h int, c string) {
	if w < 1 || h < 1 {
		return
	}
	br := call(g, "CreateSolidBrush", rgb(c))
	ob := call(g, "SelectObject", dc, br)
	op := call(g, "SelectObject", dc, call(g, "GetStockObject", 8))
	call(g, "RoundRect", dc, uintptr(x), uintptr(y), uintptr(x+w), uintptr(y+h), uintptr(min(h, 12)), uintptr(min(h, 12)))
	call(g, "SelectObject", dc, op)
	call(g, "SelectObject", dc, ob)
	call(g, "DeleteObject", br)
}
func drawSeekTrack(x, y, w int, p, d float64) {
	rounded(x, y-3, w, 6, cfg.Bg)
	if d <= 0 {
		return
	}
	f := math.Max(0, math.Min(1, p/d))
	if math.IsNaN(f) {
		return
	}
	n := int(f * float64(w))
	rounded(x, y-3, n, 6, cfg.Accent)
	rounded(x+n-5, y-5, 10, 10, cfg.Accent)
}

var volumeOpen bool
var volumeIcon, volumePopup, volumeSlider Rect
var volHover time.Time
var dragKind int // 1 volume, 2 EQ
var dragRect Rect
var dragBand int
var dragSpotify bool
var spVolumeDirty, spVolumeSending bool
var spVolumeChanged, spVolumeLastSent time.Time

func volumeValue(sp bool) int {
	if sp {
		return cfg.SPVolume
	}
	return cfg.Volume
}
func setVolume(sp bool, v int) {
	v = max(0, min(100, v))
	if volumeValue(sp) == v {
		return
	}
	if sp {
		cfg.SPVolume = v
		cfg.SPVolumeSet = true
		if v > 0 {
			cfg.SPLastVolume = v
		}
		spVolumeDirty = true
		spVolumeChanged = time.Now()
	} else {
		cfg.Volume = v
		if v > 0 {
			cfg.LocalLastVolume = v
		}
		put(settings, "volume", vi(v))
	}
	invalidate()
}
func toggleMute() {
	sp := spotifyMode
	v := volumeValue(sp)
	if v > 0 {
		setVolume(sp, 0)
	} else {
		last := cfg.LocalLastVolume
		if sp {
			last = cfg.SPLastVolume
		}
		if last <= 0 {
			last = 50
		}
		setVolume(sp, last)
	}
	save()
}
func tickVolume() {
	if !spVolumeDirty || spVolumeSending || spAccess == "" || time.Since(spVolumeLastSent) < 250*time.Millisecond {
		return
	}
	spVolumeDirty = false
	spVolumeSending = true
	spVolumeLastSent = time.Now()
	v := cfg.SPVolume
	token := spAccess
	path := fmt.Sprintf("/me/player/volume?volume_percent=%d", v)
	if spSelected != "" {
		path += "&device_id=" + url.QueryEscape(spSelected)
	}
	go func() {
		_, e := spReq(token, "PUT", path, nil)
		post(func() {
			spVolumeSending = false
			spVolumeChanged = time.Now()
			if e != nil {
				setStatus(shortErr(e))
			} else {
				fetchState()
			}
		})
	}()
}
func inside(r Rect, x, y int) bool {
	return x >= int(r.L) && x < int(r.R) && y >= int(r.T) && y < int(r.B)
}
func updateVolumeHover(x, y int) {
	old := volumeOpen
	if inside(volumeIcon, x, y) || (volumeOpen && inside(volumePopup, x, y)) || dragKind == 1 {
		volumeOpen = true
		volHover = time.Now()
	} else if volumeOpen && time.Since(volHover) > 300*time.Millisecond {
		volumeOpen = false
	}
	if old != volumeOpen {
		invalidate()
	}
}
func drawSpeaker(x, y int, muted bool, c string) {
	fill(x-9, y-4, 5, 8, c)
	linePoints([]point{{int32(x - 4), int32(y - 4)}, {int32(x + 2), int32(y - 9)}, {int32(x + 2), int32(y + 9)}, {int32(x - 4), int32(y + 4)}}, c, 2)
	if muted {
		linePoints([]point{{int32(x + 6), int32(y - 4)}, {int32(x + 13), int32(y + 4)}}, c, 2)
		linePoints([]point{{int32(x + 6), int32(y + 4)}, {int32(x + 13), int32(y - 4)}}, c, 2)
	} else {
		linePoints([]point{{int32(x + 6), int32(y - 5)}, {int32(x + 9), int32(y)}, {int32(x + 6), int32(y + 5)}}, c, 2)
		linePoints([]point{{int32(x + 10), int32(y - 8)}, {int32(x + 14), int32(y)}, {int32(x + 10), int32(y + 8)}}, c, 2)
	}
}
func drawVolume(by int) {
	x := W - 76
	v := volumeValue(spotifyMode)
	volumeIcon = rc(x, by, 56, 40)
	rounded(x, by, 56, 40, mixColor(cfg.Panel, cfg.Accent, .12))
	drawSpeaker(x+17, by+20, v == 0, cfg.Accent)
	text(x+32, by, 24, 40, fmt.Sprintf("%d", v), cfg.FG, 11, false, true)
	region(x, by, 56, 40, toggleMute)
	if !volumeOpen {
		return
	}
	px, py := W-102, by-230
	volumePopup = rc(px, py, 88, 230)
	rounded(px, py, 88, 225, mixColor(cfg.Panel, cfg.Accent, .14))
	text(px, py+6, 88, 26, fmt.Sprintf("%d%%", v), cfg.FG, 16, true, true)
	sx, sy, sh := px+44, py+42, 164
	rounded(sx-3, sy, 6, sh, cfg.Bg)
	n := v * sh / 100
	rounded(sx-3, sy+sh-n, 6, n, cfg.Accent)
	rounded(sx-8, sy+sh-n-7, 16, 14, cfg.Accent)
	volumeSlider = rc(px+12, sy-8, 64, sh+16)
	region(px, py, 88, 225, func() {})
	region(px+12, sy-8, 64, sh+16, func() {})
}

var eqSliders []eqSlider

type eqSlider struct {
	r    Rect
	band int
}

var eqDue time.Time
var eqKeepPlaying bool

func queueEQ() { eqDue = time.Now().Add(350 * time.Millisecond); save() }
func tickEQ() {
	if eqDue.IsZero() || time.Now().Before(eqDue) {
		return
	}
	eqDue = time.Time{}
	if !spotifyMode && current >= 0 && (cfg.EQ != eqApplied || eqPreparing) {
		applyEQCurrent()
	}
}
func beginDrag(h uintptr, x, y int) bool {
	if volumeOpen && inside(volumeSlider, x, y) {
		dragKind = 1
		dragRect = volumeSlider
		dragSpotify = spotifyMode
	} else if !immersive && view == "Personalizar" && settingsTab == 4 {
		for _, s := range eqSliders {
			if inside(s.r, x, y) {
				dragKind = 2
				dragRect = s.r
				dragBand = s.band
				break
			}
		}
	}
	if dragKind == 0 {
		return false
	}
	call(u, "SetCapture", h)
	updateDrag(x, y)
	return true
}
func updateDrag(x, y int) {
	if dragKind == 1 {
		top, bottom := int(dragRect.T)+8, int(dragRect.B)-8
		setVolume(dragSpotify, int(math.Round(float64(bottom-y)*100/float64(max(1, bottom-top)))))
	} else if dragKind == 2 {
		v := max(-12, min(12, int(math.Round(float64(x-int(dragRect.L))*24/float64(max(1, int(dragRect.R-dragRect.L)-1))))-12))
		if cfg.EQ[dragBand] != v {
			cfg.EQ[dragBand] = v
			eqDue = time.Now().Add(350 * time.Millisecond)
			invalidate()
		}
	}
}
func finishDrag() { dragKind = 0; save(); invalidate() }

func drawTransportIcon(x, y int, icon, c string) {
	line := func(coords ...int) {
		p := make([]point, 0, len(coords)/2)
		for i := 0; i+1 < len(coords); i += 2 {
			p = append(p, point{int32(x + coords[i]), int32(y + coords[i+1])})
		}
		linePoints(p, c, 2)
	}
	triangle := func(a, b, d point) {
		ps := [3]point{a, b, d}
		br := call(g, "CreateSolidBrush", rgb(c))
		ob := call(g, "SelectObject", dc, br)
		op := call(g, "SelectObject", dc, call(g, "GetStockObject", 8))
		call(g, "Polygon", dc, uintptr(unsafe.Pointer(&ps[0])), 3)
		call(g, "SelectObject", dc, op)
		call(g, "SelectObject", dc, ob)
		call(g, "DeleteObject", br)
	}
	switch icon {
	case "play":
		triangle(point{int32(x - 5), int32(y - 9)}, point{int32(x - 5), int32(y + 9)}, point{int32(x + 9), int32(y)})
	case "pause":
		rounded(x-6, y-9, 4, 18, c)
		rounded(x+2, y-9, 4, 18, c)
	case "prev":
		triangle(point{int32(x + 6), int32(y - 8)}, point{int32(x + 6), int32(y + 8)}, point{int32(x - 6), int32(y)})
		fill(x-8, y-8, 2, 16, c)
	case "next":
		triangle(point{int32(x - 6), int32(y - 8)}, point{int32(x - 6), int32(y + 8)}, point{int32(x + 6), int32(y)})
		fill(x+6, y-8, 2, 16, c)
	case "shuffle":
		line(-10, -5, -5, -5, 5, 5, 10, 5)
		line(-10, 5, -5, 5, -2, 2)
		line(2, -2, 5, -5, 10, -5)
		line(6, -9, 10, -5, 6, -1)
		line(6, 1, 10, 5, 6, 9)
	case "repeat":
		line(-10, -1, -10, -6, 8, -6)
		line(4, -10, 9, -6, 4, -2)
		line(10, 1, 10, 6, -8, 6)
		line(-4, 10, -9, 6, -4, 2)
	}
}

// Spotify queue: server-authoritative, no local changes to Spotify playlists.
func playlistTrackBody(contextURI, trackURI string) map[string]any {
	return map[string]any{"context_uri": contextURI, "offset": map[string]any{"uri": trackURI}, "position_ms": 0}
}
func showSPQueue() {
	switchView("Spotify")
	spQueueView = true
	scroll = 0
	fetchSPQueue()
	invalidate()
}
func fetchSPQueue() {
	if spAccess == "" || spQueueBusy {
		return
	}
	spQueueBusy = true
	token, gen := spAccess, spQueueGeneration
	go func() {
		b, err := spReq(token, "GET", "/me/player/queue", nil)
		var result struct {
			Current SPTrack   `json:"currently_playing"`
			Queue   []SPTrack `json:"queue"`
		}
		if err == nil {
			err = json.Unmarshal(b, &result)
		}
		post(func() {
			if gen != spQueueGeneration {
				return
			}
			spQueueBusy = false
			if token != spAccess {
				return
			}
			if err != nil {
				spQueueErr = shortErr(err)
				invalidate()
				return
			}
			spQueueErr = ""
			spQueueCurrent, spQueueItems = result.Current, result.Queue
			invalidate()
		})
	}()
}
func addSPQueue(t SPTrack) {
	if spAccess == "" {
		setStatus("Conecta Spotify primero.")
		return
	}
	if !strings.HasPrefix(t.URI, "spotify:track:") {
		setStatus("Canción no disponible para la cola.")
		return
	}
	if engine != nil && spSelected == "" {
		setStatus("Selecciona Lumen Soloist en Cuenta.")
		fetchDevices()
		return
	}
	if len(spQueuePending) >= 100 {
		setStatus("Demasiadas solicitudes pendientes.")
		return
	}
	spQueuePending = append(spQueuePending, t)
	sendNextSPQueue()
}
func sendNextSPQueue() {
	if spQueueAdding || len(spQueuePending) == 0 || spAccess == "" {
		return
	}
	t := spQueuePending[0]
	spQueuePending = spQueuePending[1:]
	spQueueAdding = true
	token, gen := spAccess, spQueueGeneration
	path := "/me/player/queue?uri=" + url.QueryEscape(t.URI)
	if spSelected != "" {
		path += "&device_id=" + url.QueryEscape(spSelected)
	}
	go func() {
		_, err := spReq(token, "POST", path, nil)
		post(func() {
			if gen != spQueueGeneration {
				return
			}
			spQueueAdding = false
			if err != nil {
				setStatus(shortErr(err))
			} else {
				setStatus("Añadida a la cola: " + t.Name)
			}
			if len(spQueuePending) > 0 {
				sendNextSPQueue()
			} else if spQueueView {
				fetchSPQueue()
			}
		})
	}()
}
func drawSPQueue(x, w int) {
	button(x, 103, w, 32, "Actualizar cola", false, fetchSPQueue)
	y := 146
	text(x, y, w, 24, "REPRODUCIENDO AHORA", cfg.Accent, 13, true, false)
	y += 28
	t := spQueueCurrent
	if t.URI == "" {
		t = spNow.Item
	}
	if t.Name != "" {
		fill(x, y, w, 45, cfg.Panel)
		drawThumb(x+5, y+5, t)
		text(x+46, y, w-55, 23, t.Name, cfg.FG, cfg.Size, true, false)
		text(x+46, y+23, w-55, 20, t.artist(), cfg.FG, 13, false, false)
	} else {
		text(x, y, w, 40, "No hay canción activa.", cfg.FG, 14, false, false)
	}
	y += 54
	text(x, y, w, 24, "A CONTINUACIÓN · "+fmt.Sprint(len(spQueueItems)), cfg.Accent, 13, true, false)
	y += 29
	if spQueueErr != "" {
		text(x, y, w, 32, spQueueErr, cfg.FG, 13, false, false)
		y += 36
	}
	if len(spQueueItems) == 0 {
		msg := "No hay canciones en la cola. Usa + junto a una canción."
		if spQueueBusy {
			msg = "Cargando cola..."
		}
		text(x, y, w, 34, msg, cfg.FG, 14, false, false)
		return
	}
	n := max(0, (H-125-y)/44)
	scroll = min(scroll, max(0, len(spQueueItems)-n))
	for i := scroll; i < len(spQueueItems) && i < scroll+n; i++ {
		t := spQueueItems[i]
		yy := y + (i-scroll)*44
		fill(x, yy, w, 40, cfg.Panel)
		text(x+4, yy, 26, 40, fmt.Sprint(i+1), cfg.Accent, 12, false, true)
		drawThumb(x+33, yy+3, t)
		text(x+73, yy, w-132, 23, t.Name, cfg.FG, cfg.Size, true, false)
		text(x+73, yy+23, w-132, 17, t.artist(), cfg.FG, 13, false, false)
		text(x+w-55, yy, 50, 40, fmtTime(float64(t.Duration)/1000), cfg.FG, 12, false, true)
	}
}
