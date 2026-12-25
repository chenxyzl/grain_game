package internal

import (
	"errors"
	"strings"
	"time"
)

// TransferAppStatus tracks the lifecycle of a player transfer application submitted via CS portal or paid web page.
type TransferAppStatus string

const (
	TransferAppPending   TransferAppStatus = "pending"
	TransferAppExecuting TransferAppStatus = "executing"
	TransferAppCompleted TransferAppStatus = "completed"
	TransferAppFailed    TransferAppStatus = "failed"
	TransferAppRejected  TransferAppStatus = "rejected"
	TransferAppCanceled  TransferAppStatus = "canceled"
)

// TransferPaymentStatus tracks paid transfer order verification state (extensible for future paid transfers).
type TransferPaymentStatus string

const (
	PaymentFree     TransferPaymentStatus = "free"
	PaymentUnpaid   TransferPaymentStatus = "unpaid"
	PaymentPaid     TransferPaymentStatus = "paid"
	PaymentRefunded TransferPaymentStatus = "refunded"
)

const (
	TransferChannelCSPortal = "cs_portal"
	TransferChannelWebPaid  = "web_paid"

	defaultTransferAppLimit     = 50
	maxTransferAppLimit         = 200
	defaultBatchApproveMaxItems = 100
)

var (
	ErrTransferAppConflict = errors.New("transfer application is no longer pending or cannot be transitioned")
	ErrTransferAppUnpaid   = errors.New("transfer application payment has not been completed")
)

// TransferApplication represents a player's server-transfer request submitted via Customer Service / Paid Portal
// awaiting backend review (single approve/reject or batch approve execution).
type TransferApplication struct {
	ID             string                `bson:"_id" json:"id"`
	AccountID      int64                 `bson:"accountId" json:"accountId"`
	CharacterID    int64                 `bson:"characterId" json:"characterId"`
	CharacterName  string                `bson:"characterName,omitempty" json:"characterName,omitempty"`
	SourceServerID string                `bson:"sourceServerId" json:"sourceServerId"`
	TargetServerID string                `bson:"targetServerId" json:"targetServerId"`
	Channel        string                `bson:"channel" json:"channel"`
	OrderID        string                `bson:"orderId,omitempty" json:"orderId,omitempty"`
	PaymentStatus  TransferPaymentStatus `bson:"paymentStatus" json:"paymentStatus"`
	FeeCents       int64                 `bson:"feeCents,omitempty" json:"feeCents,omitempty"`
	Currency       string                `bson:"currency,omitempty" json:"currency,omitempty"`
	Note           string                `bson:"note,omitempty" json:"note,omitempty"`
	Status         TransferAppStatus     `bson:"status" json:"status"`
	ApplicantID    string                `bson:"applicantId,omitempty" json:"applicantId,omitempty"`
	ApplicantName  string                `bson:"applicantName,omitempty" json:"applicantName,omitempty"`
	ReviewerID     string                `bson:"reviewerId,omitempty" json:"reviewerId,omitempty"`
	ReviewerName   string                `bson:"reviewerName,omitempty" json:"reviewerName,omitempty"`
	ReviewComment  string                `bson:"reviewComment,omitempty" json:"reviewComment,omitempty"`
	TransferID     string                `bson:"transferId,omitempty" json:"transferId,omitempty"`
	Error          string                `bson:"error,omitempty" json:"error,omitempty"`
	CreatedAt      time.Time             `bson:"createdAt" json:"createdAt"`
	UpdatedAt      time.Time             `bson:"updatedAt" json:"updatedAt"`
	ExecutedAt     *time.Time            `bson:"executedAt,omitempty" json:"executedAt,omitempty"`
}

// TransferAppFilter narrows queries on transfer applications.
type TransferAppFilter struct {
	Status         TransferAppStatus
	SourceServerID string
	TargetServerID string
	CharacterID    int64
	OrderID        string
	Limit          int
}

func validPaymentStatus(s TransferPaymentStatus) bool {
	switch s {
	case PaymentFree, PaymentUnpaid, PaymentPaid, PaymentRefunded:
		return true
	default:
		return false
	}
}

func normalizeTransferChannel(raw string) string {
	c := strings.TrimSpace(raw)
	if c == "" {
		return TransferChannelCSPortal
	}
	return c
}
