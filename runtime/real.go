package runtime

import (
	"math"
	"strconv"
)

// AbsReal returns the absolute value of x.
func AbsReal(x float64) float64 { return math.Abs(x) }

// SqrReal returns x * x.
func SqrReal(x float64) float64 { return x * x }

// Trunc returns the integer part of x, toward zero.
func Trunc(x float64) int {
	// The integers reach from -limit to limit - 1.
	const limit = 1 + float64(^uint(0)>>1)
	if n := math.Trunc(x); n >= -limit && n < limit {
		return int(n)
	}
	return noInt(x)
}

// Round returns the nearest integer, with ties away from zero.
func Round(x float64) int { return Trunc(math.Round(x)) }

func noInt(x float64) int {
	panic(strconv.FormatFloat(x, 'g', -1, 64) + " is too large for an integer")
}

// Sin, Cos, Exp, Ln, Sqrt, and Arctan are the required real functions.
func Sin(x float64) float64    { return math.Sin(x) }
func Cos(x float64) float64    { return math.Cos(x) }
func Exp(x float64) float64    { return math.Exp(x) }
func Arctan(x float64) float64 { return math.Atan(x) }

// Ln panics when x is not positive.
func Ln(x float64) float64 {
	if x <= 0 {
		panic("ln domain")
	}
	return math.Log(x)
}

// Sqrt panics when x is negative.
func Sqrt(x float64) float64 {
	if x < 0 {
		panic("sqrt domain")
	}
	return math.Sqrt(x)
}
