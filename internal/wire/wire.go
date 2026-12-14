package wire

type Setup struct {
	Options []KeyValuePair `proto:"kvp_list_remaining"`
}

func (m *Setup) Type() ControlMessageType {
	return ControlMessageTypeSetup
}

const maxGoAwayURILength = 8192

type GoAway struct {
	NewSessionURI string `proto:"tlv_string,max=maxGoAwayURILength"`
	Timeout       uint64 `proto:"varint"`
}

func (m *GoAway) Type() ControlMessageType {
	return ControlMessageTypeGoAway
}

type Subscribe struct {
	RequestID      uint64      `proto:"varint"`
	TrackNamespace [][]byte    `proto:"track_namespace"`
	TrackName      []byte      `proto:"track_name,namespace=TrackNamespace"`
	Parameters     []Parameter `proto:"param_list"`
}

func (m *Subscribe) Type() ControlMessageType {
	return ControlMessageTypeSubscribe
}

type SubscribeOk struct {
	TrackAlias uint64         `proto:"varint"`
	Parameters []Parameter    `proto:"param_list"`
	Properties []KeyValuePair `proto:"kvp_list_remaining"`
}

func (m *SubscribeOk) Type() ControlMessageType {
	return ControlMessageTypeSubscribeOk
}

type Publish struct {
	RequestID      uint64         `proto:"varint"`
	TrackNamespace [][]byte       `proto:"track_namespace"`
	TrackName      []byte         `proto:"track_name,namespace=TrackNamespace"`
	TrackAlias     uint64         `proto:"varint"`
	Parameters     []Parameter    `proto:"param_list"`
	Properties     []KeyValuePair `proto:"kvp_list_remaining"`
}

func (m *Publish) Type() ControlMessageType {
	return ControlMessageTypePublish
}

type PublishDone struct {
	StatusCode  uint64 `proto:"varint"`
	StreamCount uint64 `proto:"varint"`
	ErrorReason string `proto:"reason_phrase"`
}

func (m *PublishDone) Type() ControlMessageType {
	return ControlMessageTypePublishDone
}

type Fetch struct {
	RequestID      uint64      `proto:"varint"`
	TrackNamespace [][]byte    `proto:"track_namespace"`
	TrackName      []byte      `proto:"track_name,namespace=TrackNamespace"`
	Parameters     []Parameter `proto:"param_list"`
}

func (m *Fetch) Type() ControlMessageType {
	return ControlMessageTypeFetch
}

type TrackStatus struct {
	RequestID      uint64      `proto:"varint"`
	TrackNamespace [][]byte    `proto:"track_namespace"`
	TrackName      []byte      `proto:"track_name,namespace=TrackNamespace"`
	Parameters     []Parameter `proto:"param_list"`
}

func (m *TrackStatus) Type() ControlMessageType {
	return ControlMessageTypeTrackStatus
}

type PublishNamespace struct {
	RequestID      uint64      `proto:"varint"`
	TrackNamespace [][]byte    `proto:"track_namespace"`
	Parameters     []Parameter `proto:"param_list"`
}

func (m *PublishNamespace) Type() ControlMessageType {
	return ControlMessageTypePublishNamespace
}

type SubscribeNamespace struct {
	RequestID            uint64      `proto:"varint"`
	TrackNamespacePrefix [][]byte    `proto:"track_namespace"`
	Parameters           []Parameter `proto:"param_list"`
}

func (m *SubscribeNamespace) Type() ControlMessageType {
	return ControlMessageTypeSubscribeNamespace
}

type SubscribeTracks struct {
	RequestID            uint64      `proto:"varint"`
	TrackNamespacePrefix [][]byte    `proto:"track_namespace"`
	Parameters           []Parameter `proto:"param_list"`
}

func (m *SubscribeTracks) Type() ControlMessageType {
	return ControlMessageTypeSubscribeTracks
}

type Namespace struct {
	TrackNamespaceSuffix [][]byte    `proto:"track_namespace"`
	Parameters           []Parameter `proto:"param_list"`
}

func (m *Namespace) Type() ControlMessageType {
	return ControlMessageTypeNamespace
}

type NamespaceDone struct {
	TrackNamespaceSuffix [][]byte `proto:"track_namespace"`
}

func (m *NamespaceDone) Type() ControlMessageType {
	return ControlMessageTypeNamespaceDone
}

type PublishSkipped struct {
	TrackNamespaceSuffix [][]byte `proto:"track_namespace"`
	TrackName            []byte   `proto:"track_name,namespace=TrackNamespaceSuffix"`
}

func (m *PublishSkipped) Type() ControlMessageType {
	return ControlMessageTypePublishSkipped
}

type PublishStateNotify struct {
	Parameters []Parameter `proto:"param_list"`
}

func (m *PublishStateNotify) Type() ControlMessageType {
	return ControlMessageTypePublishStateNotify
}

type RequestUpdate struct {
	RequestID  uint64      `proto:"varint"`
	Parameters []Parameter `proto:"param_list"`
}

func (m *RequestUpdate) Type() ControlMessageType {
	return ControlMessageTypeRequestUpdate
}

type RequestOk struct {
	Parameters []Parameter    `proto:"param_list"`
	Properties []KeyValuePair `proto:"kvp_list_remaining"`
}

func (m *RequestOk) Type() ControlMessageType {
	return ControlMessageTypeRequestOk
}

const (
	RequestErrorDetailRedirect            uint64 = 0x01
	RequestErrorDetailUnsupportedProperty uint64 = 0x02
)

type Redirect struct {
	ConnectURI     string   `proto:"tlv_string"`
	TrackNamespace [][]byte `proto:"track_namespace"`
	TrackName      []byte   `proto:"redirect_track_name,namespace=TrackNamespace"`
}

type RequestError struct {
	ErrorCode     uint64         `proto:"varint"`
	RetryInterval uint64         `proto:"varint"`
	ErrorReason   string         `proto:"reason_phrase"`
	Details       []KeyValuePair `proto:"kvp_list_remaining"`
}

func (m *RequestError) Type() ControlMessageType {
	return ControlMessageTypeRequestError
}

type FetchHeader struct {
	RequestID uint64 `proto:"varint"`
}

func (m *FetchHeader) Type() ControlMessageType {
	return ControlMessageTypeFetchHeader
}

// wiregen:message
type Padding struct {
}

func (m *Padding) Type() ControlMessageType {
	return ControlMessageTypePadding
}
