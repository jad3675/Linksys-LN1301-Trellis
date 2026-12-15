package platform

import (
	"os"
	"path/filepath"
	"strings"
)

// LEDState is what the status light should say.
type LEDState int

// LED states, in the order an operator would care about them.
const (
	LEDSeeking  LEDState = iota // blue, slow blink: waiting to join
	LEDAdopting                 // green, fast blink: adoption window open
	LEDHealthy                  // blue, solid
	LEDTrouble                  // red, slow blink: lost primary or apply failed
)

// SetLED drives the status LED. On hardware without the expected LEDs it
// does nothing. The MX4300 exposes red:status, green:status and blue:status.
func (p *Platform) SetLED(s LEDState) {
	leds := p.statusLEDs()
	if len(leds) == 0 {
		return
	}
	for _, l := range leds {
		p.ledWrite(l, "trigger", "none")
		p.ledWrite(l, "brightness", "0")
	}
	on := func(color string, blinkMs string) {
		l, ok := leds[color]
		if !ok {
			return
		}
		if blinkMs == "" {
			p.ledWrite(l, "brightness", "255")
			return
		}
		p.ledWrite(l, "trigger", "timer")
		p.ledWrite(l, "delay_on", blinkMs)
		p.ledWrite(l, "delay_off", blinkMs)
	}
	switch s {
	case LEDSeeking:
		on("blue", "800")
	case LEDAdopting:
		on("green", "200")
	case LEDHealthy:
		on("blue", "")
	case LEDTrouble:
		on("red", "800")
	}
}

// statusLEDs maps colour to LED directory name for *:status LEDs.
func (p *Platform) statusLEDs() map[string]string {
	ents, err := os.ReadDir(p.path("sys/class/leds"))
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, e := range ents {
		name := e.Name()
		color, fn, ok := strings.Cut(name, ":")
		if !ok || !strings.HasPrefix(fn, "status") {
			continue
		}
		if _, dup := out[color]; !dup {
			out[color] = name
		}
	}
	return out
}

func (p *Platform) ledWrite(led, attr, val string) {
	_ = os.WriteFile(filepath.Join(p.path("sys/class/leds"), led, attr), []byte(val), 0o644)
}
