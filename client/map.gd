extends Control

var origin := Vector2.ZERO
var half := 64.0
var facing := 0.0
var contacts: Array = []

func _draw():
	var c := Vector2(100,100)
	draw_rect(Rect2(0,0,200,200), Color("10262dee"))
	var turf := [Color("436955"),Color("507463"),Color("597651"),Color("4b695e")]
	for i in 4:
		draw_rect(Rect2(12+(i%2)*88,12+(i/2)*88,88,88),turf[i])
	var scale_factor := 88.0 / half
	var town := Vector2.ONE * (32.0*scale_factor)
	draw_rect(Rect2(c-town,town*2),Color("afead437"))
	draw_rect(Rect2(c-town,town*2),Color("afead4a0"),false,1.0)
	draw_line(Vector2(12,100),Vector2(188,100),Color("f5ce83"))
	draw_line(Vector2(100,12),Vector2(100,188),Color("f5ce83"))
	var p := c+origin*scale_factor
	draw_circle(p,10*scale_factor,Color("82fae643"))
	for item in contacts:
		draw_circle(c+item[0]*scale_factor,3.0,Color("ffa863") if item[1] else Color("cbb0ff"))
	draw_circle(p,4,Color.WHITE)
	draw_line(p,p+Vector2.UP.rotated(-facing)*12,Color.WHITE,2.0)
	draw_string(ThemeDB.fallback_font,Vector2(106,28),"N",HORIZONTAL_ALIGNMENT_LEFT,-1,13,Color.WHITE)
