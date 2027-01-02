### Changed
- **Excel export of the energy data in 40 to 50 % less time** (platform#332): the workbook is packed with the deflate of
  `klauspost/compress` (already in the module, now a direct dependency), and the check of a metering point's active
  period no longer computes the calendar day for every cell. Content, format and size of the file stay the same.
