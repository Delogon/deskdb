package bigdata

import "strings"

// Small vocabularies, in a Zipf-like order (the head is picked most). English
// and German so that tests of search, collation and embeddings meet umlauts,
// the sharp s and compound words.
var (
	wordsEN = strings.Fields(`the of and to in a is that for it as was with be by on not he this are or his from at which but have an had they you were their one all we can her has there been if more when will would who so no
	record table field report system data value project customer order review plan team update change market budget service process quality design source result model growth cost price support release
	history network energy health policy research method simple balance current future public private general local national common special important possible different available following several during between against without within through because another however whether although
	storage backup restore index search query filter column schedule account invoice delivery shipment warehouse supplier contract payment forecast analysis summary meeting decision priority risk`)
	wordsDE = strings.Fields(`der die und in den von zu das mit sich des auf für ist im dem nicht ein eine als auch es an werden aus er hat dass sie nach wird bei einer um am sind noch wie einem über einen so zum war haben nur oder aber vor zur bis mehr durch man sein wurde sei
	Bericht Tabelle Feld System Daten Wert Projekt Kunde Bestellung Prüfung Planung Team Änderung Markt Haushalt Dienst Prozess Qualität Entwurf Quelle Ergebnis Modell Wachstum Kosten Preis Unterstützung Veröffentlichung
	Geschichte Netzwerk Energie Gesundheit Politik Forschung Methode einfach Gleichgewicht aktuell Zukunft öffentlich privat allgemein lokal national gemeinsam besonders wichtig möglich verschieden verfügbar folgend mehrere während zwischen gegen ohne innerhalb
	Speicherung Sicherung Wiederherstellung Suche Abfrage Spalte Zeitplan Konto Rechnung Lieferung Sendung Lager Lieferant Vertrag Zahlung Prognose Analyse Zusammenfassung Besprechung Entscheidung Priorität Risiko Straße Größe Maßnahme Geschäftsführung Datenbankverwaltung Versicherungsunternehmen`)

	firstNames = strings.Fields(`Anna Ben Clara David Emma Felix Greta Hans Ida Jonas Klara Lukas Mia Noah Olga Paul Rosa Sven Tina Uwe Vera Willi Yara Zoe Amir Bruno Chen Dora Elif Finn Gita Hugo Iris Jan Kemal Lea Max Nora Otto Pia Quentin Ruth Sami Tim Ulla Viktor Wanda Xaver Yusuf Zita`)
	lastNames  = strings.Fields(`Müller Schmidt Schneider Fischer Weber Meyer Wagner Becker Schulz Hoffmann Koch Richter Klein Wolf Schröder Neumann Schwarz Zimmermann Braun Krüger Hofmann Hartmann Lange Schmitt Werner Krause Meier Lehmann Schmid Schulze Maier Köhler Herrmann König Walter Mayer Huber Kaiser Fuchs Peters Lang Scholz Möller Weiß Jung Hahn Schubert Vogel Friedrich`)
	cities     = []string{"Berlin", "Hamburg", "München", "Köln", "Frankfurt", "Stuttgart", "Düsseldorf", "Leipzig", "Dortmund", "Essen", "Bremen", "Dresden", "Hannover", "Nürnberg", "Duisburg", "Bochum", "Wuppertal", "Bielefeld", "Bonn", "Münster", "Wien", "Graz", "Zürich", "Basel", "Bern", "Lyon", "Paris", "Milano", "Utrecht", "Gent"}
	products   = []string{"Notebook", "Monitor", "Keyboard", "Dock", "Router", "Cable", "Headset", "Webcam", "Printer", "Toner", "Chair", "Desk", "Lamp", "Shelf", "Cabinet", "Whiteboard", "Projector", "Tablet", "Phone", "Charger"}
)

// appendSentence appends n words picked from the vocabulary, the first with a
// capital letter and the last followed by a full stop.
func appendWords(b []byte, r *splitmix, vocab []string, n int) []byte {
	for i := 0; i < n; i++ {
		if i > 0 {
			b = append(b, ' ')
		}
		w := vocab[r.zipf(len(vocab))]
		if i == 0 && len(w) > 0 && w[0] >= 'a' && w[0] <= 'z' {
			b = append(b, w[0]-32)
			b = append(b, w[1:]...)
			continue
		}
		b = append(b, w...)
	}
	return b
}

// appendParagraph appends sentences of 6 to 16 words until it holds at least
// the wanted number of words.
func appendParagraph(b []byte, r *splitmix, vocab []string, words int) []byte {
	for words > 0 {
		n := 6 + r.intn(11)
		if n > words {
			n = words
		}
		b = appendWords(b, r, vocab, n)
		b = append(b, '.', ' ')
		words -= n
	}
	if len(b) > 0 && b[len(b)-1] == ' ' {
		b = b[:len(b)-1]
	}
	return b
}
