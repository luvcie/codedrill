package ui

import (
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/luvcie/codedrill/internal/drill"
	"github.com/luvcie/codedrill/internal/storage"
)

const (
	backToBackVect2ID = "rank05-vect2"
	backToBackLifeID  = "rank05-life"
)

type backToBackSession struct {
	life      *drill.Drill
	vect2Time time.Duration
	lifeTime  time.Duration
}

func (m *MainModel) backToBackDrills() (vect2, life *drill.Drill) {
	vect2 = drill.Find(m.drills, backToBackVect2ID)
	life = drill.Find(m.drills, backToBackLifeID)
	if vect2 == nil || vect2.ID != backToBackVect2ID || life == nil || life.ID != backToBackLifeID {
		return nil, nil
	}
	return vect2, life
}

func (m *MainModel) startBackToBack() {
	vect2, life := m.backToBackDrills()
	if vect2 != nil {
		m.backToBack = &backToBackSession{life: life}
		m.openBriefing(vect2)
	}
}

func (m *MainModel) cancelBackToBack() bool {
	if m.backToBack == nil {
		return false
	}
	m.backToBack = nil
	m.resultReview = nil
	m.state = StateMenu
	return true
}

func (m *MainModel) advanceBackToBack() {
	m.resultReview = nil
	if m.resultDrill.ID == backToBackVect2ID {
		m.openBriefing(m.backToBack.life)
	} else {
		m.state = StateBackToBackDone
	}
}

func (m *MainModel) viewBackToBackDone() string {
	s := m.backToBack
	const titleWidth = 16
	total := padCell("Total", titleWidth) + storage.FormatDuration(s.vect2Time+s.lifeTime)
	lines := []string{
		AccentStyle.Bold(true).Render("BACK TO BACK COMPLETE"),
		"",
		padCell("Vect2", titleWidth) + storage.FormatDuration(s.vect2Time),
		padCell("Game of Life", titleWidth) + storage.FormatDuration(s.lifeTime),
		lipgloss.NewStyle().Foreground(ColorBorder).Render(strings.Repeat("─", len(total))),
		total,
	}
	return m.screenHeader("back to back · rank 05") + "\n\n" + indentLines(strings.Join(lines, "\n"))
}
