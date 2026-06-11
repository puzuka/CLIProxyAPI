package helps

import "testing"

func TestCountOpenAIChatTokensIncludesVideoURLObject(t *testing.T) {
	enc, err := TokenizerForModel("gpt-4o")
	if err != nil {
		t.Fatalf("TokenizerForModel() error = %v", err)
	}

	base := []byte(`{
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "Describe this content"}
				]
			}
		]
	}`)

	withVideo := []byte(`{
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "Describe this content"},
					{"type": "video_url", "video_url": {"url": "https://www.youtube.com/watch?v=R2_joUqbbAQ"}}
				]
			}
		]
	}`)

	baseCount, err := CountOpenAIChatTokens(enc, base)
	if err != nil {
		t.Fatalf("CountOpenAIChatTokens(base) error = %v", err)
	}

	videoCount, err := CountOpenAIChatTokens(enc, withVideo)
	if err != nil {
		t.Fatalf("CountOpenAIChatTokens(withVideo) error = %v", err)
	}

	if videoCount <= baseCount {
		t.Fatalf("video payload token count = %d, want > base count %d", videoCount, baseCount)
	}
}

func TestCountOpenAIChatTokensIncludesVideoURLString(t *testing.T) {
	enc, err := TokenizerForModel("gpt-4o")
	if err != nil {
		t.Fatalf("TokenizerForModel() error = %v", err)
	}

	withVideo := []byte(`{
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "video_url", "video_url": "https://youtu.be/R2_joUqbbAQ"}
				]
			}
		]
	}`)

	videoCount, err := CountOpenAIChatTokens(enc, withVideo)
	if err != nil {
		t.Fatalf("CountOpenAIChatTokens(withVideo) error = %v", err)
	}

	if videoCount <= 0 {
		t.Fatalf("video payload token count = %d, want > 0", videoCount)
	}
}
