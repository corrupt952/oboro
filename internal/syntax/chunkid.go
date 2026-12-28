package syntax

import "strings"

const chunkIDMax = 59

func ChunkID(chunkname string) string {
	if i := strings.IndexByte(chunkname, 0); i >= 0 {
		chunkname = chunkname[:i]
	}
	if chunkname != "" {
		rest := chunkname[1:]
		switch chunkname[0] {
		case '=':
			return rest[:min(len(rest), chunkIDMax)]
		case '@':
			if len(rest) > chunkIDMax {
				return "..." + rest[len(rest)-(chunkIDMax-3):]
			}
			return rest
		}
	}
	const room = chunkIDMax - len(`[string "..."]`)
	line, _, more := strings.Cut(chunkname, "\n")
	if !more && len(line) < room {
		return `[string "` + line + `"]`
	}
	return `[string "` + line[:min(len(line), room)] + `..."]`
}
