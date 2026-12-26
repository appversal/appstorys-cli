package project

import "testing"

// The SDK is for iOS only. A watch or TV app is an application target too, told
// apart by its product type or by the SDK it builds with.
func TestIOSOtherPlatforms(t *testing.T) {
	dir := t.TempDir()
	writePBX(t, dir, `// !$*UTF8*$!
{
	objectVersion = 77;
	objects = {
		Y1 = {isa = PBXFileSystemSynchronizedRootGroup; path = App; sourceTree = "<group>"; };
		Y2 = {isa = PBXFileSystemSynchronizedRootGroup; path = Watch; sourceTree = "<group>"; };
		Y3 = {isa = PBXFileSystemSynchronizedRootGroup; path = Old; sourceTree = "<group>"; };
		Y5 = {isa = PBXFileSystemSynchronizedRootGroup; path = TV; sourceTree = "<group>"; };
		Y4 = {isa = PBXFileSystemSynchronizedRootGroup; path = Shared; sourceTree = "<group>"; };
		G0 = {isa = PBXGroup; children = (Y1, Y2, Y3, Y4, Y5); sourceTree = "<group>"; };
		T1 = {isa = PBXNativeTarget; buildPhases = (); buildConfigurationList = L1; fileSystemSynchronizedGroups = (Y1, Y4); name = App; productType = "com.apple.product-type.application"; };
		T2 = {isa = PBXNativeTarget; buildPhases = (); buildConfigurationList = L2; fileSystemSynchronizedGroups = (Y2, Y4); name = Watch; productType = "com.apple.product-type.application"; };
		T3 = {isa = PBXNativeTarget; buildPhases = (); fileSystemSynchronizedGroups = (Y3); name = Old; productType = "com.apple.product-type.application.watchapp2"; };
		T4 = {isa = PBXNativeTarget; buildPhases = (); buildConfigurationList = L4; fileSystemSynchronizedGroups = (Y5); name = TV; productType = "com.apple.product-type.application"; };
		C4 = {isa = XCBuildConfiguration; buildSettings = {
			SDKROOT = appletvos;
		};  name = Debug; };
		L4 = {isa = XCConfigurationList; buildConfigurations = (C4); };
		C1 = {isa = XCBuildConfiguration; buildSettings = {
			SDKROOT = iphoneos;
		};  name = Debug; };
		C2 = {isa = XCBuildConfiguration; buildSettings = {
			SDKROOT = watchos;
		};  name = Debug; };
		L1 = {isa = XCConfigurationList; buildConfigurations = (C1); };
		L2 = {isa = XCConfigurationList; buildConfigurations = (C2); };
		P1 = {isa = PBXProject; mainGroup = G0; targets = (T1, T2, T3, T4); };
	};
	rootObject = P1;
}
`)
	elsewhere := IOSOtherPlatforms(dir)
	for file, want := range map[string]bool{"App/A.swift": false, "Watch/A.swift": true, "Old/A.swift": true, "TV/A.swift": true, "Shared/A.swift": false, "Else/A.swift": false} {
		if got := elsewhere(file); got != want {
			t.Errorf("%s: %v, want %v", file, got, want)
		}
	}
}
