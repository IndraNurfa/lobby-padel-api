package venue

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Settings are the columns of the single venue row.
type Settings struct {
	ID                        uuid.UUID
	Name                      string
	Timezone                  string
	HoldWindowMinutes         int
	HoldEndBeforeStartMinutes int
	MinOnlineLeadMinutes      int
	MaxAdvanceDays            int
	MaxBookingHours           int
	MaxUnpaidHolds            int
	RefundCutoffHours         int
}

// SettingsChange holds the settings to change; nil means unchanged.
type SettingsChange struct {
	HoldWindowMinutes, HoldEndBeforeStartMinutes, MinOnlineLeadMinutes *int
	MaxAdvanceDays, MaxBookingHours, MaxUnpaidHolds, RefundCutoffHours *int
}

// CourtType groups courts that share a price.
type CourtType struct {
	ID          uuid.UUID
	Name        string
	HourlyPrice int64
	IsActive    bool
}

// Court is a bookable court with its type's name and price.
type Court struct {
	ID          uuid.UUID
	Name        string
	CourtTypeID uuid.UUID
	TypeName    string
	HourlyPrice int64
	IsActive    bool
	TypeActive  bool
}

// Bookable reports whether new bookings may be made on the court.
func (c Court) Bookable() bool { return c.IsActive && c.TypeActive }

// Block takes a court out of use for maintenance or an event.
type Block struct {
	ID       uuid.UUID
	VenueID  uuid.UUID
	CourtID  uuid.UUID
	StartsAt time.Time
	EndsAt   time.Time
	Reason   string
}

// SlotClaimer occupies court time. The booking module owns the claims and
// implements this; both calls run inside the caller's transaction.
type SlotClaimer interface {
	// ClaimBlock fails with SLOT_UNAVAILABLE when the range is taken.
	ClaimBlock(ctx context.Context, b Block) error
	ReleaseBlock(ctx context.Context, blockID uuid.UUID) error
}
