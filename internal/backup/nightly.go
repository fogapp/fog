package backup

import (
	"strconv"
	"time"

	"gitea.lan/matthew/fog/internal/store"
)

// nightlyHour is when a new server's backups run, by its own clock: after
// anyone is likely to be up, and before the morning.
const nightlyHour = 3

// ScheduleNightly gives a new server its nightly backup hour. Until there is
// one nothing is backed up on a schedule — no app, no Drive, no recovery
// kit, and so nothing for an offsite target to hold — though every app says
// its backups are on. An hour already set is left alone.
func ScheduleNightly(st *store.Store, now time.Time) error {
	have, err := st.GetSetting(SettingBackupHourUTC)
	if err != nil || have != "" {
		return err
	}
	local := time.Date(now.Year(), now.Month(), now.Day(), nightlyHour, 0, 0, 0, now.Location())
	return st.SetSetting(SettingBackupHourUTC, strconv.Itoa(local.UTC().Hour()))
}
