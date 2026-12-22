package nextstep

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/webtor-io/web-ui/handlers/session"
)

// Assignment is a request's bucket and arm. Bucket is -1 when the browser has
// no session id.
type Assignment struct {
	Bucket int
	Arm    string
}

type assignmentKey struct{}

// WithAssignment puts a on ctx: the middleware does, and so do tests that
// need a control request.
func WithAssignment(ctx context.Context, a Assignment) context.Context {
	return context.WithValue(ctx, assignmentKey{}, a)
}

// FromContext is the request's assignment; nothing assigned reads as
// {-1, ArmTreatment}, never an empty arm. A *gin.Context is read through its
// request: its own Value misses the key (ContextWithFallback is off), and
// passing c compiles.
func FromContext(ctx context.Context) Assignment {
	if gc, ok := ctx.(*gin.Context); ok && gc.Request != nil {
		ctx = gc.Request.Context()
	}
	if a, ok := ctx.Value(assignmentKey{}).(Assignment); ok {
		return a
	}
	return Assignment{Bucket: -1, Arm: ArmTreatment}
}

// Middleware assigns every request its bucket and arm. It reads the session
// id, so it is mounted right after the session middleware. A nil receiver
// still counts the bucket: the series before the A/A week and after a
// rollback has it, with everyone in treatment.
func (k *Control) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		b := Bucket(session.ID(c))
		a := Assignment{Bucket: b, Arm: k.Arm(b, time.Now())}
		c.Request = c.Request.WithContext(WithAssignment(c.Request.Context(), a))
		c.Next()
	}
}
