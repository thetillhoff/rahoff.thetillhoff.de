-- Imprint and privacy notice become ordinary free-layout pages below the start page. The footer links to them by path.
-- Only a site that already holds pages gets them: an empty database stays empty for the import.
INSERT INTO pages(parent_id, layout, title, slug, path, position, visible, updated_at)
SELECT 1, 'free', 'Impressum', 'impressum', '/impressum', COALESCE((SELECT MAX(position) FROM pages WHERE parent_id = 1), 0) + 1, 1, strftime('%s', 'now')
WHERE EXISTS (SELECT 1 FROM pages WHERE id <> 1) AND NOT EXISTS (SELECT 1 FROM pages WHERE path = '/impressum' AND deleted_at IS NULL);

INSERT INTO pages(parent_id, layout, title, slug, path, position, visible, updated_at)
SELECT 1, 'free', 'Datenschutz', 'datenschutz', '/datenschutz', COALESCE((SELECT MAX(position) FROM pages WHERE parent_id = 1), 0) + 1, 1, strftime('%s', 'now')
WHERE EXISTS (SELECT 1 FROM pages WHERE id <> 1) AND NOT EXISTS (SELECT 1 FROM pages WHERE path = '/datenschutz' AND deleted_at IS NULL);

INSERT INTO blocks(page_id, type, position, data)
SELECT id, 'text', 0, json_object('html', '<p>Angaben gemäß § 5 DDG.</p>
<h2>Verantwortlich</h2>
<p>Rainer Hoffmann<br>Mittelweg 10<br>88483 Burgrieden</p>
<h2>Kontakt</h2>
<p>E-Mail: <a href="mailto:rahoff@email.de">rahoff@email.de</a></p>
<h2>Haftung für Inhalte</h2>
<p>Die Inhalte dieser Webseite wurden mit größter Sorgfalt erstellt. Für die Richtigkeit, Vollständigkeit und Aktualität der Inhalte kann jedoch keine Gewähr übernommen werden.</p>
<p>Als Diensteanbieter ist der Verantwortliche nach § 7 Abs. 1 DDG für eigene Inhalte auf diesen Seiten nach den allgemeinen Gesetzen verantwortlich. Nach §§ 8 bis 10 DDG ist er nicht verpflichtet, übermittelte oder gespeicherte fremde Informationen zu überwachen oder nach Umständen zu forschen, die auf eine rechtswidrige Tätigkeit hinweisen.</p>
<p>Verpflichtungen zur Entfernung oder Sperrung der Nutzung von Informationen nach den allgemeinen Gesetzen bleiben unberührt. Eine Haftung ist erst ab dem Zeitpunkt der Kenntnis einer konkreten Rechtsverletzung möglich. Bei Bekanntwerden von entsprechenden Rechtsverletzungen werden diese Inhalte umgehend entfernt.</p>')
FROM pages WHERE path = '/impressum' AND deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM blocks WHERE page_id = pages.id);

INSERT INTO blocks(page_id, type, position, data)
SELECT id, 'text', 0, json_object('html', '<h2>Verantwortlicher</h2>
<p>Rainer Hoffmann, Mittelweg 10, 88483 Burgrieden. E-Mail: <a href="mailto:rahoff@email.de">rahoff@email.de</a></p>
<h2>Betrieb der Webseite</h2>
<p>Die Webseite läuft auf einem Server bei der Hetzner Online GmbH. Der Server liefert die Seiten aus. Die Webseite lädt keine Schriften, Skripte oder Bilder von anderen Anbietern nach.</p>
<h2>Cloudflare</h2>
<p>Alle Anfragen laufen über das Netzwerk der Cloudflare, Inc. Cloudflare verarbeitet dabei die IP-Adresse der Besucher. Cloudflare leitet daraus das Herkunftsland ab und schützt die Webseite vor Missbrauch. Rechtsgrundlage ist Art. 6 Abs. 1 lit. f DSGVO (Betrieb und Sicherheit der Webseite).</p>
<h2>Besucherstatistik</h2>
<p>Die Webseite zählt Seitenaufrufe auf dem Server. Es gibt keine Skripte im Browser und keine Cookies dafür. Pro Aufruf werden diese Daten gespeichert:</p>
<ul>
<li>Zeitpunkt und aufgerufene Seite</li>
<li>Art des Besuchers: Person, KI-Dienst oder Suchmaschinen-Roboter, nach dem Browser-Kennzeichen (User-Agent)</li>
<li>Herkunftsland</li>
<li>Version der IP-Adresse (IPv4 oder IPv6)</li>
<li>die verweisende Webseite (nur der Name der Webseite)</li>
<li>ein Prüfwert aus der IP-Adresse (ein mit einem geheimen Schlüssel berechneter Hash-Wert, um Besucher zu zählen)</li>
</ul>
<p>Die IP-Adresse selbst wird nicht gespeichert. Prüfwert und verweisende Webseite werden nach 90 Tagen gelöscht. Die übrigen Angaben bleiben als Zähler erhalten und lassen keinen Rückschluss auf Personen zu. Rechtsgrundlage ist Art. 6 Abs. 1 lit. f DSGVO. Das Interesse ist, zu verstehen, welche Werke Besucher ansehen.</p>
<h2>Anmeldung der Bearbeiter</h2>
<p>Zum Schutz der Anmeldung vor Missbrauch verarbeitet der Server die IP-Adresse: bei Fehlversuchen für 10 Minuten im Arbeitsspeicher, bei Anmeldungen der Bearbeiter als Prüfwert, solange die Anmeldung gespeichert ist. Rechtsgrundlage ist Art. 6 Abs. 1 lit. f DSGVO.</p>
<p>Nur die Bearbeiter der Webseite melden sich an. Dafür setzt die Webseite ein Cookie, das die Anmeldung hält. Besucher erhalten kein Cookie.</p>
<h2>Kontakt</h2>
<p>Die Webseite hat kein Kontaktformular. Eine Anfrage entsteht über den E-Mail-Link der Webseite in Ihrem eigenen E-Mail-Programm. Die Daten der E-Mail werden nur zur Bearbeitung Ihrer Anfrage verwendet.</p>
<h2>Ihre Rechte</h2>
<p>Sie haben das Recht auf Auskunft, Berichtigung, Löschung, Einschränkung der Verarbeitung und Widerspruch. Wenden Sie sich dafür an die oben genannte E-Mail-Adresse. Sie können sich außerdem bei einer Datenschutz-Aufsichtsbehörde beschweren, zum Beispiel beim Landesbeauftragten für den Datenschutz und die Informationsfreiheit Baden-Württemberg.</p>')
FROM pages WHERE path = '/datenschutz' AND deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM blocks WHERE page_id = pages.id);
