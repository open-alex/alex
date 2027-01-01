import * as React from "react"
import { cn } from "cn"
import { Slider as SliderPrimitive } from "radix-ui"

function Slider({ className, "aria-label": label, "aria-valuetext": text, id, ...props }: React.ComponentProps<typeof SliderPrimitive.Root>) {
  return (
    <SliderPrimitive.Root
      data-slot="slider"
      className={cn("relative flex w-full touch-none items-center select-none data-[disabled]:opacity-50", className)}
      {...props}
    >
      <SliderPrimitive.Track data-slot="slider-track" className="relative h-1 w-full grow overflow-hidden rounded-full bg-fill-2">
        <SliderPrimitive.Range data-slot="slider-range" className="absolute h-full bg-foreground/70" />
      </SliderPrimitive.Track>
      <SliderPrimitive.Thumb
        id={id}
        aria-label={label}
        aria-valuetext={text}
        data-slot="slider-thumb"
        className="block size-3.5 shrink-0 cursor-pointer rounded-full bg-white shadow-[0_0_0_1px_rgb(0_0_0/18%),0_1px_3px_rgb(0_0_0/25%)] transition-shadow outline-none focus-visible:ring-4 focus-visible:ring-ring/50"
      />
    </SliderPrimitive.Root>
  )
}

export { Slider }
