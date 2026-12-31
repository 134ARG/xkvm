package native

type EmptyNativeInterface struct{}

func (*EmptyNativeInterface) VideoSetRateControl(int32, bool, int32, int32) error { return nil }
func (*EmptyNativeInterface) VideoSetEncoder(int32) error                         { return nil }
func (*EmptyNativeInterface) VideoSetEDID(string) error                           { return nil }
func (*EmptyNativeInterface) VideoGetEDID() (string, error)                       { return "", nil }
func (*EmptyNativeInterface) VideoLogStatus() (string, error)                     { return "", nil }
func (*EmptyNativeInterface) VideoStop() error                                    { return nil }
func (*EmptyNativeInterface) VideoStart() error                                   { return nil }
func (*EmptyNativeInterface) VideoRequestIDR() error                              { return nil }
