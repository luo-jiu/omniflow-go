package library

type Library struct {
	ID           uint64 `json:"id"`
	UserID       uint64 `json:"userId"`
	Name         string `json:"name"`
	Starred      bool   `json:"starred"`
	AccessLocked bool   `json:"accessLocked"`
}

// AccessLockPolicy is the private server-side definition of a library's access lock.
type AccessLockPolicy struct {
	OwnerID   uint64
	Version   int64
	PublicKey []byte
}
