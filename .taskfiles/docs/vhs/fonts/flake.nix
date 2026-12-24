{
  description = "Fonts of the demo recordings";

  # Renovate does not update this commit. Raise it to update the fonts, then
  # record every tape again.
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/1e69be93f90631933f1b6cb823bc985c152d2575";

  outputs =
    { self, nixpkgs }:
    {
      packages =
        nixpkgs.lib.genAttrs
          [
            "aarch64-darwin"
            "aarch64-linux"
            "x86_64-linux"
          ]
          (
            system:
            let
              pkgs = nixpkgs.legacyPackages.${system};
            in
            {
              # vhs does not follow a symlink to a directory, and the profile
              # of devbox links each font directory that only one package
              # has. So this package copies every font into one directory.
              #
              # vhs draws a variable font at its default weight, which is
              # Light for Fira Code and Thin for Noto Sans Hebrew. It cannot
              # draw the variable fonts of Noto Sans CJK. So Fira Code and
              # Noto Sans CJK come from their static builds, and fonttools
              # sets Noto Sans Hebrew to Regular. The other variable fonts
              # default to Regular.
              #
              # noto-fonts covers every script, and several of its families
              # share one, such as Noto Nastaliq Urdu and Noto Sans Arabic.
              # This package holds one family for each script and symbol set
              # that the testdata uses. It leaves out Noto Sans Math, which
              # also maps Arabic letters and symbols such as the check mark.
              default = pkgs.runCommand "vhs-fonts" { nativeBuildInputs = [ pkgs.python3Packages.fonttools ]; } ''
                dir=$out/share/fonts/vhs
                mkdir -p "$dir"
                cp ${
                  pkgs.fira-code.override { useVariableFont = false; }
                }/share/fonts/truetype/FiraCode-{Regular,Bold}.ttf "$dir"
                cp ${pkgs.noto-fonts-cjk-sans-static}/share/fonts/opentype/noto-cjk/NotoSansCJK-{Regular,Bold}.ttc "$dir"
                cp ${pkgs.noto-fonts}/share/fonts/noto/{NotoSans,NotoSansArabic,NotoSansSymbols}.ttf "$dir"
                cp ${pkgs.noto-fonts}/share/fonts/noto/NotoSansSymbols2-Regular.otf "$dir"
                cp ${pkgs.noto-fonts-color-emoji}/share/fonts/noto/NotoColorEmoji.ttf "$dir"
                fonttools varLib.instancer ${pkgs.noto-fonts}/share/fonts/noto/NotoSansHebrew.ttf \
                  wght=400 wdth=100 --update-name-table -o "$dir/NotoSansHebrew.ttf"
              '';
            }
          );
    };
}
