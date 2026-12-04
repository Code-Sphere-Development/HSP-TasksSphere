# HSP-TasksSphere

TasksSphere-Plugin für HomeSphere. Es bringt eine [TasksSphere](https://github.com/Code-Sphere-Development/TasksSphere)-Instanz
nach HomeSphere: To-do-Listen, einen Kalender der Termine und drei Zähler. Plugin-ID: `taskssphere`. Das Plugin liefert nur
Quelldaten; Rechte, Zuweisung, Rotation und Erinnerungen bleiben Sache des Kerns.

## Was es kann

| In HomeSphere | Herkunft |
|---|---|
| Eine Liste je **Checkliste** (ohne Fälligkeit) | `api/task-lists` (Typ `checklist`), Einträge aus `api/task-lists/{id}` |
| Liste **Aufgaben** | alle offenen Aufgaben aus `api/tasks` mit Fälligkeit (Datum, Uhrzeit) und Wiederholungs-Kennzeichen |
| Erledigungen der Aufgaben | `api/tasks/completed` (`planned_at`, Zeitpunkt), an den Aufgaben als `Completions` |
| Kalender **Termine** (nur lesend) | `api/tasks/occurrences?start&end`, Wiederholungen aufgelöst |
| Gerät **TasksSphere** | Sensoren **Überfällig**, **Heute fällig**, **Heute erledigt** (Namen nach Systemsprache, de/en) |

**Zuständige Person.** TasksSphere nennt die zuständige Person einer Aufgabe nur als ID (`assigned_to`), nicht mit Name oder
E-Mail. Gehört die Aufgabe dem Inhaber des Tokens, meldet das Plugin dessen Namen und E-Mail aus `api/profile` als `Assignee` an
den Kern; der ordnet sie dem passenden HomeSphere-Benutzer zu (E-Mail gegen Benutzername, sonst Name gegen Anzeige- oder
Benutzername; ohne eindeutigen Treffer steht die Aufgabe auf „Zuweisung nötig“). Aufgaben anderer Personen kommen ohne Angabe.
Das braucht einen Kern mit dem SDK-Feld `TaskItem.Assignee`; der Release-Workflow muss dafür auf einen neueren Kern-Commit zeigen.

Schreibend: Anlegen, Ändern, Löschen sowie Erledigen und Wieder-Öffnen (`complete`/`uncomplete` mit `planned_at`, wie in der
Home-Assistant-Integration). Bei Checklisten-Einträgen ist „erledigt“ ein Ändern von `is_completed`.

Die Notiz eines Checklisten-Eintrags ist seine Beschreibung. Eine Aufgabe, die genau um 00:00:00 fällig ist, gilt als Aufgabe mit
Datum ohne Uhrzeit (TasksSphere schreibt ein reines Datum als `<Datum> 00:00:00`); im Kalender ist sie ein Ganztagstermin.
Termine dauern 30 Minuten (Aufgaben haben keine Dauer).

Ändert sich etwas in TasksSphere, merkt das Plugin es beim nächsten Abruf und meldet es dem Kern (`ProviderChanged`), nur bei einer
echten Änderung und nur für die betroffenen Listen. Die Schreibvorgänge antworten mit dem frischen Stand aus TasksSphere.

## Installation

In HomeSphere unter **Verwaltung → Erweiterungen → Plugins → Von GitHub installieren** die Repo-URL
`https://github.com/Code-Sphere-Development/HSP-TasksSphere` eintragen. HomeSphere lädt das Paket des neuesten Releases für die
eigene Plattform (linux/amd64, linux/arm64 oder darwin/arm64 für die Entwicklung auf dem Mac), installiert es deaktiviert und sucht
danach alle 6 Stunden nach neuen Releases. Die Pakete sind nicht signiert: nur aus diesem Repo installieren.

## Einrichtung

1. In TasksSphere unter *Profil → API-Token* einen Token erzeugen. Das Passwort wird nicht benötigt.
2. In der Verwaltung unter Plugins → TasksSphere konfigurieren und aktivieren:
   - `base_url`: Adresse der Instanz, `http://` oder `https://`, z. B. `https://tasks.example.org`,
   - `token`: der API-Token (der Kern versiegelt ihn; er wird nie geloggt),
   - `poll_minutes`: Abfrageintervall, 1–120, Standard 5.
3. **Verwaltung → Aufgaben → „Listen aus Plugin übernehmen“** übernimmt die Listen (die Liste „Aufgaben“ und je eine pro
   Checkliste) in HomeSphere.
4. **Kalender → Quelle hinzufügen → Plugin** bindet den Kalender „Termine“ ein.

Beim Start wird der Token über `GET /api/profile` geprüft. Lehnt TasksSphere ihn ab (HTTP 401 oder 403), steht das im Status des
Plugins als „authentication failed“, die Zähler sind „nicht verfügbar“ (Grund `auth_failed`), und das Plugin prüft beim nächsten
Intervall erneut. Die Plugin-Aktionen (nur Administratoren) sind `status` (konfiguriert, verbunden, letzter Fehler im Klartext,
letzte erfolgreiche Abfrage) und `refresh` (sofort abfragen). Ein einzelner fehlgeschlagener Abruf lässt die Zähler stehen; erst
der dritte in Folge macht sie nicht verfügbar.

## Zeitzone

TasksSphere liefert Zeitpunkte wie `2026-09-15 08:00:00` ohne Zonenangabe: Wanduhrzeit. Das Protokoll gibt dem Plugin die Zeitzone des
Kerns nicht mit. Das Plugin läuft auf demselben Rechner wie der Kern und nutzt deshalb die Zeitzone des Prozesses: die Umgebungsvariable
`TZ`, sonst die Systemzeitzone. Fälligkeiten und Termine gibt das Plugin als Wanduhrzeit an den Kern weiter (der liest sie in seiner Zeitzone); die Zeitzone des
Plugins fließt nur in Berechnungen ein: die Zähler (überfällig, heute), die Erledigungszeitpunkte und das Fenster der Termine.
Haben Kern und Plugin dieselbe Zeitzone (im Haushalt der Normalfall), stimmt alles.

## Grenzen, die aus der API stammen

Diese Punkte sind keine Nachlässigkeit des Plugins, sondern Eigenschaften der Schnittstelle (sinngemäß aus dem README der
Home-Assistant-Integration).

**Der Sensor „Heute erledigt“ kann zu niedrig stehen.** `GET /api/tasks/completed` liefert höchstens zehn Einträge, serverseitig fest
verdrahtet. Wer an einem Tag mehr abhakt, sieht die Zahl bei zehn stehenbleiben. Aus demselben Grund melden die Aufgaben nur ihre
jüngsten Erledigungen.

**Nur die jüngsten zehn Erledigungen lassen sich zurücknehmen.** Was nicht mehr in dieser Liste steht, erscheint in HomeSphere nicht
als erledigter Eintrag und kann dort folglich nicht wieder geöffnet werden (eine einmalige, erledigte Aufgabe verschwindet nach zehn
weiteren Erledigungen aus der Liste). In TasksSphere selbst geht es weiterhin.

**Einträge lassen sich nicht umsortieren.** Die API kennt zwar ein Feld für die Position, aber keinen Weg, mehrere Einträge in einem
Zug neu zu ordnen; das Plugin bietet es nicht an.

**Zeitpunkte haben keine Zonenangabe.** Der Wert ist Wanduhrzeit in der Zeitzone der Aufgabe, das Plugin verankert ihn in der Zeitzone
des Kerns (siehe oben). Bei Aufgaben in fremden Zeitzonen kann das um Stunden danebenliegen.

**Je Checkliste eine Anfrage.** Die Übersicht liefert die Einträge nicht mit, also holt das Plugin jede Checkliste einzeln. Bei fünf
Listen sind das sieben bis acht Anfragen je Abruf (Listen, Checklisten, Aufgaben, Erledigungen, einmalig das Profil). Im Haushalt
unbedenklich, bei vielen Listen wäre ein Sammelendpunkt in TasksSphere die bessere Antwort.

Voraussetzung ist ein TasksSphere mit `POST /api/tasks/{task}/uncomplete`, sonst lässt sich ein Haken nicht wieder entfernen.

## Sicherheit

Der Token steht nur im Header `Authorization` und weder in Fehlern noch in Logs; Antworttexte werden nie geloggt. `base_url` muss
`http` oder `https` sein, ohne Zugangsdaten. Jeder Aufruf hat eine Zeitgrenze (20 s) und beachtet die Frist der Anfrage des Kerns;
Antworten über 4 MiB werden abgewiesen, Weiterleitungen nicht verfolgt (der Token soll nicht weiterwandern). `http://` ist
unverschlüsselt: im Heimnetz vertretbar, sonst `https://` verwenden.

## Entwicklung

```bash
make test                                   # go test ./...
make check SMARTHOME=/pfad/zu/smarthome     # baut und lässt den Kern das Paket prüfen (market pack)
make package SMARTHOME=/pfad/zu/smarthome   # dist/taskssphere-<version>-<os>-<arch>.tar.gz
```

Lokal baut das Plugin gegen das SDK in einem Checkout von HomeSphere. Dafür eine `go.work` anlegen (sie ist nicht im Repo):

```
go 1.27

use .

replace github.com/Code-Sphere-Development/HomeSphere/sdk/go => /pfad/zu/HomeSphere/sdk/go
```

Die Tests laufen gegen einen `httptest`-Fake von TasksSphere, nie gegen einen echten Server.

## Release

1. Version in `plugin/plugin.yaml` erhöhen und committen.
2. Tag `v<version>` setzen und pushen (`git tag v0.1.0 && git push origin v0.1.0`).
3. Der Workflow `.github/workflows/release.yml` prüft, dass der Tag zur Version passt, baut den Kern (für `market pack`) aus dem
   öffentlichen HomeSphere-Repo, testet, paketiert für linux/amd64, linux/arm64 und darwin/arm64 und legt das GitHub-Release mit den
   Paketen an. Der Release baut gegen das SDK auf `main` von HomeSphere, nicht gegen den in `go.mod` festgehaltenen Stand.
4. HomeSphere erkennt das neue Release beim nächsten Abgleich; aktualisiert wird auf Klick.
