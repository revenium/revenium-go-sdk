package anthropic

import (
	"errors"
	"net/http"
	"sync"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"
)

type bedrockSetup struct {
	mu      sync.Mutex
	adapter *BedrockAdapter
}

func (s *bedrockSetup) adapterFor(cfg *Config) (*BedrockAdapter, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wanted := *cfg
	if s.adapter != nil && *s.adapter.config == wanted {
		return s.adapter, nil
	}
	adapter, err := NewBedrockAdapter(&wanted)
	if err != nil {
		return nil, err
	}
	s.adapter = adapter
	return adapter, nil
}

func (s *bedrockSetup) dropIfUnusable(adapter *BedrockAdapter, err error) {
	if !needsNewBedrockSetup(err) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.adapter == adapter {
		s.adapter = nil
	}
}

func needsNewBedrockSetup(err error) bool {
	var bedrockCall *smithy.OperationError
	if !errors.As(err, &bedrockCall) {
		return false
	}
	status, answered := bedrockAnswerStatus(bedrockCall)
	return !answered || status == http.StatusUnauthorized || status == http.StatusForbidden
}

func bedrockAnswerStatus(bedrockCall *smithy.OperationError) (status int, answered bool) {
	var credentialCall *smithy.OperationError
	if errors.As(bedrockCall.Err, &credentialCall) {
		return 0, false
	}
	var answer *awshttp.ResponseError
	if !errors.As(bedrockCall.Err, &answer) || answer.HTTPStatusCode() == 0 {
		return 0, false
	}
	return answer.HTTPStatusCode(), true
}
