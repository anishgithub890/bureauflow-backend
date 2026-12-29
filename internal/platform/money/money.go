// Package money calculates in whole fils without floating point. See ADR 0005.
package money

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
)

const (
	// Max is the largest amount the API accepts: the largest integer that every JSON
	// client can represent exactly.
	Max int64 = 1<<53 - 1

	fractionDigits = 3
	thousandths    = 1000
	basisPoints    = 10_000
	filsPerDirham  = 100
)

var (
	// ErrTooLarge means a result does not fit the API's limit.
	ErrTooLarge = errors.New("amount is too large")
	// ErrQuantity means the text is not a quantity such as "100" or "2.5".
	ErrQuantity = errors.New("not a valid quantity")
)

// Quantity counts thousandths of a unit.
type Quantity int64

// String writes a quantity the way the API and the database do, for example "2.500".
func (q Quantity) String() string {
	return fmt.Sprintf("%d.%0*d", q/thousandths, fractionDigits, q%thousandths)
}

// ParseQuantity reads a positive decimal with at most three decimal places. The API
// contract has already limited its length.
func ParseQuantity(text string) (Quantity, error) {
	quantity, err := ParseQuantityOrZero(text)
	if err == nil && quantity == 0 {
		return 0, ErrQuantity
	}
	return quantity, err
}

// ParseQuantityOrZero is ParseQuantity for quantities that may be zero.
func ParseQuantityOrZero(text string) (Quantity, error) {
	whole, fraction, _ := strings.Cut(text, ".")
	if whole == "" || len(fraction) > fractionDigits {
		return 0, ErrQuantity
	}
	var value int64
	for _, digit := range whole + fraction + strings.Repeat("0", fractionDigits-len(fraction)) {
		if digit < '0' || digit > '9' || value > Max/10 {
			return 0, ErrQuantity
		}
		value = value*10 + int64(digit-'0')
	}
	return Quantity(value), nil
}

// Totals are the amounts of one line or one document.
type Totals struct{ Net, Tax, Gross int64 }

// Line calculates one line. Net and tax are rounded separately, with halves rounded up.
func Line(quantity Quantity, unitPrice int64, taxRateBps int) (Totals, error) {
	net, err := multiplyAndRound(int64(quantity), unitPrice, thousandths)
	if err != nil {
		return Totals{}, err
	}
	tax, err := multiplyAndRound(net, int64(taxRateBps), basisPoints)
	if err != nil {
		return Totals{}, err
	}
	return Totals{}.Add(Totals{Net: net, Tax: tax, Gross: net + tax})
}

// Add returns the sum, or ErrTooLarge. Both sides are at most 2*Max, so int64 cannot overflow.
func (t Totals) Add(other Totals) (Totals, error) {
	sum := Totals{Net: t.Net + other.Net, Tax: t.Tax + other.Tax, Gross: t.Gross + other.Gross}
	if sum.Gross > Max {
		return Totals{}, ErrTooLarge
	}
	return sum, nil
}

func multiplyAndRound(a, b, divisor int64) (int64, error) {
	product := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	product.Add(product, big.NewInt(divisor/2)) // every divisor is even
	product.Quo(product, big.NewInt(divisor))
	if !product.IsInt64() || product.Int64() > Max {
		return 0, ErrTooLarge
	}
	return product.Int64(), nil
}

// Format writes a non-negative amount for people, for example "AED 3,000.00".
func Format(minor int64) string {
	dirhams := fmt.Sprint(minor / filsPerDirham)
	for i := len(dirhams) - 3; i > 0; i -= 3 {
		dirhams = dirhams[:i] + "," + dirhams[i:]
	}
	return fmt.Sprintf("AED %s.%02d", dirhams, minor%filsPerDirham)
}
