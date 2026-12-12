package stargifts

import "testing"

func TestStarterGiftAssets(t *testing.T) {
	for _, gift := range starterGifts {
		name := gift.asset
		t.Run(name, func(t *testing.T) {
			filename := name + ".json"
			data, err := starterAssets.ReadFile("starter/" + filename)
			if err != nil {
				t.Fatal(err)
			}
			animation, err := prepareAnimation(filename, data)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := prepareAnimation(name+".tgs", animation.TGS); err != nil {
				t.Fatalf("generated sticker cannot be read as TGS: %v", err)
			}
		})
	}
}
