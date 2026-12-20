package views

import (
	"fmt"
	"strconv"

	"ledger/internal/money"
	"ledger/internal/reports"
)

// The chart is drawn in its own units and scaled to the page by CSS. At 375px
// one unit is about a tenth of a pixel.
const (
	chartWidth  = 3600
	chartLeft   = 500
	chartTop    = 100
	chartBottom = 1750 // the month labels go below this
)

type chartBar struct {
	X, Y, Width, Height int
	Class, Title        string
}

type chartText struct {
	X, Y  int
	Value string
}

type chart struct {
	Bars   []chartBar
	Grid   []int // y of the lines at the largest and smallest value
	ZeroY  int
	Values []chartText
	Months []chartText
}

// newChart places a pair of bars per month. Refunds can make a month negative,
// so the zero line moves to fit. Floats here are pixel positions, not money.
func newChart(months []reports.MonthTotal) chart {
	var lo, hi int64
	for _, m := range months {
		lo = min(lo, m.IncomeCents, m.ExpenseCents)
		hi = max(hi, m.IncomeCents, m.ExpenseCents)
	}
	span := float64(max(hi-lo, 1))
	y := func(v int64) int {
		if hi == lo {
			return chartBottom
		}
		return chartTop + int(float64(hi-v)/span*(chartBottom-chartTop))
	}
	c := chart{ZeroY: y(0)}
	for _, v := range []int64{hi, lo} {
		if v != 0 {
			c.Grid = append(c.Grid, y(v))
			c.Values = append(c.Values, chartText{chartLeft - 40, y(v) + 40, chartShort(v)})
		}
	}
	c.Values = append(c.Values, chartText{chartLeft - 40, c.ZeroY + 40, "0"})

	if len(months) == 0 {
		return c
	}
	slot := float64(chartWidth-chartLeft) / float64(len(months))
	width := max(int(slot*0.38), 1)
	every, layout := 1, "Jan"
	if len(months) > 12 {
		every, layout = (len(months)+5)/6, "Jan 06"
	}
	for i, m := range months {
		left := chartLeft + int(float64(i)*slot+slot*0.12)
		for j, s := range []struct {
			class, name string
			cents       int64
		}{{"report-income", "Income", m.IncomeCents}, {"report-expense", "Expenses", m.ExpenseCents}} {
			if s.cents == 0 {
				continue
			}
			top, bottom := y(s.cents), c.ZeroY
			if top > bottom {
				top, bottom = bottom, top
			}
			c.Bars = append(c.Bars, chartBar{
				X: left + j*width, Y: top, Width: width, Height: max(bottom-top, 4), Class: s.class,
				Title: fmt.Sprintf("%s %s: %s", s.name, m.Month.Time().Format("Jan 2006"), money.Format(s.cents)),
			})
		}
		if i%every == 0 {
			// The last label is kept inside the drawing.
			label := m.Month.Time().Format(layout)
			x := min(left+width, chartWidth-len(label)*35)
			c.Months = append(c.Months, chartText{x, chartBottom + 180, label})
		}
	}
	return c
}

// chartShort abbreviates an axis value: 950, 12k, 1.5M.
func chartShort(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	dollars := cents / 100
	switch {
	case dollars >= 1_000_000:
		return sign + strconv.FormatInt(dollars/1_000_000, 10) + "." + strconv.FormatInt(dollars%1_000_000/100_000, 10) + "M"
	case dollars >= 10_000:
		return sign + strconv.FormatInt(dollars/1000, 10) + "k"
	}
	return sign + strconv.FormatInt(dollars, 10)
}

func itoa(n int) string { return strconv.Itoa(n) }
