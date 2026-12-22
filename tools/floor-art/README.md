# Floor art

The trading pit's background and character sprites were generated with
Vertex AI's image model (`gemini-3.1-flash-image`, global location) and cut
into sprites here.

    python -I gen.py <out dir>              # backgrounds and character sheets (billed to the project)
    python -I slice.py <out dir> ../../web/public/floor

`gen.py` uses the gcloud login for a token. Character sheets are drawn on
magenta (#FF00FF); `slice.py` keys it out, keeps held items attached,
crops each character, scales it to 128 px high and writes
`web/public/floor/sprites/atlas.json`. The pit uses `bg-flash-3`.
