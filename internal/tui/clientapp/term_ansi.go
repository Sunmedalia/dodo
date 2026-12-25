package clientapp

import (
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// drawANSILine renders one line with lightweight SGR escape parsing so terminal
// colors, bold, dim, and reverse attributes display faithfully without core/terminal deps.
func drawANSILine(scr tcell.Screen, x0, y, maxW int, line string) {
	drawANSILineStyled(scr, x0, y, maxW, line, tcell.StyleDefault)
}

func drawANSILineStyled(scr tcell.Screen, x0, y, maxW int, line string, baseStyle tcell.Style) {
	if scr == nil || maxW <= 0 || y < 0 {
		return
	}
	sw, sh := scr.Size()
	if y >= sh || x0 >= sw {
		return
	}
	limit := min(x0+maxW, sw)
	style := baseStyle
	x := x0
	i := 0
	for i < len(line) && x < limit {
		if line[i] == 0x1b {
			if i+1 >= len(line) {
				break
			}
			switch line[i+1] {
			case '[':
				j := i + 2
				for j < len(line) && (line[j] < 0x40 || line[j] > 0x7e) {
					j++
				}
				if j < len(line) {
					if line[j] == 'm' {
						style = applySGRWithBase(style, baseStyle, line[i+2:j])
					}
					i = j + 1
				} else {
					i = len(line)
				}
			case ']':
				j := i + 2
				for j < len(line) {
					if line[j] == 0x07 {
						j++
						break
					}
					if line[j] == 0x1b && j+1 < len(line) && line[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
			case 'P', '^', '_', 'X':
				j := i + 2
				for j < len(line) {
					if line[j] == 0x1b && j+1 < len(line) && line[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
			case '(', ')', '*', '+', '#', '%':
				if i+2 < len(line) {
					i += 3
				} else {
					i = len(line)
				}
			default:
				i += 2
			}
			continue
		}
		nextEsc := strings.IndexByte(line[i:], 0x1b)
		var seg string
		if nextEsc < 0 {
			seg = line[i:]
			i = len(line)
		} else {
			seg = line[i : i+nextEsc]
			i += nextEsc
		}
		g := uniseg.NewGraphemes(seg)
		for g.Next() && x < limit {
			str := g.Str()
			if str == "\t" {
				str = " "
			}
			for _, r := range str {
				if r < 32 || r == 127 {
					str = " "
					break
				}
			}
			gw := g.Width()
			if gw < 1 {
				gw = 1
			}
			if x+gw > limit {
				break
			}
			scr.Put(x, y, str, style)
			x += gw
		}
	}
}

func applySGRWithBase(style, baseStyle tcell.Style, params string) tcell.Style {
	if params == "" || params == "0" {
		return baseStyle
	}
	parts := strings.Split(params, ";")
	for i := 0; i < len(parts); i++ {
		code, err := strconv.Atoi(parts[i])
		if err != nil {
			continue
		}
		switch {
		case code == 0:
			style = baseStyle
		case code == 1:
			style = style.Bold(true)
		case code == 2:
			style = style.Dim(true)
		case code == 7:
			style = style.Reverse(true)
		case code == 22:
			style = style.Bold(false).Dim(false)
		case code == 27:
			style = style.Reverse(false)
		case code >= 30 && code <= 37:
			style = style.Foreground(tcell.PaletteColor(code - 30))
		case code == 39:
			style = style.Foreground(baseStyle.GetForeground())
		case code >= 40 && code <= 47:
			style = style.Background(tcell.PaletteColor(code - 40))
		case code == 49:
			style = style.Background(baseStyle.GetBackground())
		case code >= 90 && code <= 97:
			style = style.Foreground(tcell.PaletteColor(code - 90 + 8))
		case code >= 100 && code <= 107:
			style = style.Background(tcell.PaletteColor(code - 100 + 8))
		case (code == 38 || code == 48) && i+2 < len(parts) && parts[i+1] == "5":
			if idx, err := strconv.Atoi(parts[i+2]); err == nil && idx >= 0 && idx <= 255 {
				if code == 38 {
					style = style.Foreground(tcell.PaletteColor(idx))
				} else {
					style = style.Background(tcell.PaletteColor(idx))
				}
			}
			i += 2
		case (code == 38 || code == 48) && i+4 < len(parts) && parts[i+1] == "2":
			r, err1 := strconv.Atoi(parts[i+2])
			g, err2 := strconv.Atoi(parts[i+3])
			b, err3 := strconv.Atoi(parts[i+4])
			if err1 == nil && err2 == nil && err3 == nil {
				c := tcell.NewRGBColor(clampByte(r), clampByte(g), clampByte(b))
				if code == 38 {
					style = style.Foreground(c)
				} else {
					style = style.Background(c)
				}
			}
			i += 4
		}
	}
	return style
}

func clampByte(v int) int32 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return int32(v)
}
