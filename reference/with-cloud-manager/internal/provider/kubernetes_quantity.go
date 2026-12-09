package provider

import (
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

var nodeQuantity = regexp.MustCompile(`^([0-9]+(?:\.[0-9]*)?|\.[0-9]+)([eE][+-]?[0-9]+|[KMGTPE]i|[numkMGTPE])?$`)

func parseKubernetesQuantity(value string) (*big.Rat, bool) {
	if len(value) > 64 {
		return nil, false
	}
	parts := nodeQuantity.FindStringSubmatch(value)
	if parts == nil {
		return nil, false
	}
	quantity, valid := new(big.Rat).SetString(parts[1])
	if !valid {
		return nil, false
	}
	suffix := parts[2]
	if suffix == "" {
		return quantity, true
	}
	if binary, ok := strings.CutSuffix(suffix, "i"); ok {
		scale := uint(10 * (strings.Index("KMGTPE", binary) + 1))
		factor := new(big.Int).Lsh(big.NewInt(1), scale)
		return quantity.Mul(quantity, new(big.Rat).SetInt(factor)), true
	}
	power, ok := quantityDecimalPower(suffix)
	if !ok {
		return nil, false
	}
	if power >= 0 {
		factor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(power)), nil)
		return quantity.Mul(quantity, new(big.Rat).SetInt(factor)), true
	}
	factor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-power)), nil)
	return quantity.Quo(quantity, new(big.Rat).SetInt(factor)), true
}

func quantityDecimalPower(suffix string) (int, bool) {
	if len(suffix) > 1 {
		power, err := strconv.Atoi(suffix[1:])
		return power, err == nil && power >= -128 && power <= 128
	}
	if subunit := strings.Index("num", suffix); subunit >= 0 {
		return -9 + subunit*3, true
	}
	return 3 * (strings.Index("kMGTPE", suffix) + 1), true
}

// KubernetesQuantityUnits 四舍五入到非负目标单位，无法转换时返回零。
func KubernetesQuantityUnits(value string, scale int64) int64 {
	units, _ := KubernetesQuantityInt(value, scale)
	return units
}

// KubernetesQuantityInt 保留零值和无法解析之间的区别。
func KubernetesQuantityInt(value string, scale int64) (int64, bool) {
	quantity, ok := parseKubernetesQuantity(value)
	if !ok || scale <= 0 {
		return 0, false
	}
	quantity.Mul(quantity, big.NewRat(scale, 1))
	quantity.Add(quantity, big.NewRat(1, 2))
	units := new(big.Int).Quo(quantity.Num(), quantity.Denom())
	if !units.IsInt64() {
		return 0, false
	}
	return units.Int64(), true
}
