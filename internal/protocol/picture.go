package protocol

// PicturePath goes before the ID of a picture where the path of a file of a turn is asked for.
const PicturePath = "alex-picture:"

// Picture is what an executor looked at in a step: a file on the device, or the
// picture itself if a tool gave it one.
type Picture struct {
	Path string
	Data []byte
}
