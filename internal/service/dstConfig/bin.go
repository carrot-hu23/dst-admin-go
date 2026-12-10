package dstConfig

const (
	Bin64WithPatch     = 164
	BinLuaJITWithPatch = 200
)

func PerformancePatchEnabled(bin int) bool { return bin == Bin64WithPatch || bin == BinLuaJITWithPatch }

func BaseBin(bin int) int {
	switch bin {
	case Bin64WithPatch:
		return 64
	case BinLuaJITWithPatch:
		return 100
	default:
		return bin
	}
}
