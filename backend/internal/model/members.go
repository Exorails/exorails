package model

import "time"

// EnvMember is a person on the access list of an environment that is not
// open to the whole organization.
type EnvMember struct {
	EnvID     string    `db:"env_id" json:"envId"`
	UserID    string    `db:"user_id" json:"userId"`
	Role      string    `db:"role" json:"role"`
	CreatedAt time.Time `db:"created_at" json:"createdAt"`
}
