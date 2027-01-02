### Fixed
- **Excel import: the repeated hour on the day winter time starts no longer counts too much** (platform#330, known-errors
  #29). With participation factor columns (TF) in the file, the second 02:xx row added its base value **and** its TF value
  (2 + 3 kWh became 8 instead of 5). Now each row counts once: its TF value if it is above 0, else its base value.
  Only the Excel import, and only times that occur twice in the sheet. Data already imported is not touched: import the file of that day again.
