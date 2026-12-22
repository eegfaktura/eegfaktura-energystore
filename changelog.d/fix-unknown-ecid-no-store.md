### Security
- **Reads no longer create a store** (known-errors #36, 261129-mm1; security relevant — details not published): a read of a community that has no stored energy data yet creates nothing on disk any more. All endpoints answer as before (empty data, `lastRecordDate` and the Excel export 404). Only the MQTT import, the Excel upload and the `cmd` tools create a store.
