### Added
- **The access line of a report names its size** (platform#333): `POST /eeg/v2/{ecid}/report` adds
  `report.time_windows` (true/false), `report.period` (`Y`, `YH`, `YQ`, `YM`, else `other`) and
  `report.metering_points` (number requested) to the `http.access` line. Reports with time windows read every quarter
  hour and can now be counted and timed per community. No metering point number, no name; the response is unchanged.
