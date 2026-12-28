package types

// Parameter store keys.
var (
	KeyPoolCreationFee = []byte("PoolCreationFee")
)

func NewParams() Params {
	return Params{}
}

// default gamm module parameters.
func DefaultParams() Params {
	return Params{}
}

// validate params.
func (p Params) Validate() error {
	return nil
}
