// Package contact is how the venue reaches the person behind a booking. It is
// shared by the admin views of several modules.
package contact

// Contact is shown to admins only. An online player's phone is masked; the
// whole number is on the user detail (LLD 04 section 3).
type Contact struct{ Name, Email, Phone string }
