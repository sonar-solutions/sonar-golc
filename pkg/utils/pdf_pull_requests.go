package utils

import (
	"fmt"

	"github.com/jung-kurt/gofpdf"
)

// The heights of the pull requests section, in millimetres.
const (
	pullRequestBarsH = 30.0
	pullRequestLineH = 5.0
	// pullRequestFrameH is everything but the lines of text and the bars.
	pullRequestFrameH = 27.0
)

// renderPullRequestsSection draws how many pull requests were opened each month, for the
// repositories the report counts. Renders nothing when the scan did not count them.
func renderPullRequestsSection(pdf *gofpdf.Fpdf, tr func(string) string, summary *PullRequestSummary, marginL, contentW float64) {
	if summary == nil || summary.Counted+summary.Unavailable == 0 {
		return
	}
	lines := pullRequestLines(*summary)
	if pdf.GetY()+pullRequestFrameH+pullRequestLineH*float64(len(lines))+pullRequestBarsH > 274 {
		pdf.AddPage()
	} else {
		pdf.Ln(7)
	}
	pdf.SetFillColor(0, 115, 186)
	pdf.Rect(marginL, pdf.GetY(), contentW, 8, "F")
	pdf.SetFont("Helvetica", "B", 10)
	pdf.SetTextColor(255, 255, 255)
	pdf.SetX(marginL + 2)
	pdf.CellFormat(contentW-2, 8, "Pull Requests Opened per Month", "", 1, "L", false, 0, "")
	pdf.Ln(1)

	pdf.SetFont("Helvetica", "", 8)
	pdf.SetTextColor(60, 60, 70)
	for _, line := range lines {
		pdf.SetX(marginL)
		pdf.CellFormat(contentW, pullRequestLineH, fitToWidth(pdf, tr(line), contentW), "", 1, "L", false, 0, "")
	}
	if summary.Counted > 0 {
		drawPullRequestBars(pdf, *summary, marginL, contentW)
	}
	pdf.SetTextColor(0, 0, 0)
}

// pullRequestLines are the sentences above the chart.
func pullRequestLines(summary PullRequestSummary) []string {
	missing := ""
	if summary.Unavailable > 0 {
		repositories, reason := "repositories", ", for example: "
		if summary.Unavailable == 1 {
			repositories, reason = "repository", ": "
		}
		missing = fmt.Sprintf("the pull requests of %d %s could not be read%s%s.", summary.Unavailable, repositories, reason, summary.Reason)
	}
	if summary.Counted == 0 {
		return []string{"Not available: " + missing}
	}
	lines := []string{fmt.Sprintf("Average: %s per month. Total: %s from %s to %s, without bots.",
		summary.PerMonth(), withThousandsSeparator(summary.Total),
		summary.First().Format("January 2006"), summary.Last().Format("January 2006"))}
	if missing != "" {
		lines = append(lines, "Incomplete: "+missing)
	}
	return lines
}

func drawPullRequestBars(pdf *gofpdf.Fpdf, summary PullRequestSummary, marginL, contentW float64) {
	const gap = 5.0
	top := pdf.GetY() + 5
	base := top + pullRequestBarsH
	slot := contentW / float64(len(summary.Months))
	busiest := max(1, summary.Busiest())
	pdf.SetFillColor(0, 115, 186)
	pdf.SetFont("Helvetica", "", 7)
	for i, month := range summary.Months {
		x := marginL + float64(i)*slot
		height := pullRequestBarsH * float64(month.Count) / float64(busiest)
		pdf.Rect(x+gap/2, base-height, slot-gap, height, "F")
		pdf.SetXY(x, base-height-4)
		pdf.CellFormat(slot, 4, withThousandsSeparator(month.Count), "", 0, "C", false, 0, "")
		pdf.SetXY(x, base+1)
		pdf.CellFormat(slot, 4, month.Start.Format("Jan 06"), "", 0, "C", false, 0, "")
	}
	pdf.SetDrawColor(190, 198, 208)
	pdf.Line(marginL, base, marginL+contentW, base)
	pdf.SetXY(marginL, base+5)
}
